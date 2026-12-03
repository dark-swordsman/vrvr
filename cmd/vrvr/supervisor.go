package main

// Runs the proxy and the PO token server as child processes: restarts them when they exit
// (backing off up to 30 s), keeps their recent output in memory for the page's alerts and
// events, and appends it to <base>/logs/<name>.log (rotated at 10 MB, one old copy kept).
// On Windows the app sits in a kill-on-close job object (proc_windows.go), so the children
// and the proxy's SABR workers end with the app even when it crashes.

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vrvr/dash"
)

const ringSize = 20000

type proc struct {
	name    string // "proxy" | "pot"
	label   string // for the page
	logPath string
	build   func() (*exec.Cmd, error)

	mu       sync.Mutex
	lines    []dash.Line
	state    string // waiting | starting | running | failed | stopped
	since    time.Time
	restarts int
	cmd      *exec.Cmd
	want     bool          // should be running
	kick     chan struct{} // wakes the run loop
	exited   chan struct{} // closed when the current process exits
	lastErr  string
}

func newProc(name, label, logDir string, build func() (*exec.Cmd, error)) *proc {
	return &proc{name: name, label: label, logPath: filepath.Join(logDir, name+".log"), build: build,
		state: "waiting", since: time.Now(), kick: make(chan struct{}, 1)}
}

func (p *proc) setState(s string) {
	p.mu.Lock()
	if p.state != s {
		p.state, p.since = s, time.Now()
	}
	p.mu.Unlock()
}

func (p *proc) add(msg string) {
	msg = strings.TrimRight(msg, "\r")
	if msg == "" {
		return
	}
	now := time.Now()
	p.mu.Lock()
	p.lines = append(p.lines, dash.Line{T: now, Msg: dash.StripProxyTime(msg)})
	if len(p.lines) > ringSize {
		p.lines = append([]dash.Line(nil), p.lines[len(p.lines)-ringSize/2:]...)
	}
	p.mu.Unlock()
	appendLog(p.logPath, now.Format("2006-01-02 15:04:05 ")+msg+"\n")
}

var logMu sync.Mutex

func appendLog(path, s string) {
	logMu.Lock()
	defer logMu.Unlock()
	if fi, err := os.Stat(path); err == nil && fi.Size() > 10<<20 {
		os.Remove(path + ".1")
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		f.WriteString(s)
		f.Close()
	}
}

// Lines since now-since.
func (p *proc) Lines(since time.Duration) []dash.Line {
	cut := time.Now().Add(-since)
	p.mu.Lock()
	defer p.mu.Unlock()
	i := len(p.lines)
	for i > 0 && p.lines[i-1].T.After(cut) {
		i--
	}
	return append([]dash.Line(nil), p.lines[i:]...)
}

// Start (or keep) the program running.
func (p *proc) Start() {
	p.mu.Lock()
	first := !p.want && p.exited == nil
	p.want = true
	p.mu.Unlock()
	if first {
		go p.loop()
	}
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// Stop the program and wait for it to exit.
func (p *proc) Stop() {
	p.mu.Lock()
	p.want = false
	cmd, exited := p.cmd, p.exited
	p.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Kill()
		if exited != nil {
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
			}
		}
	}
	p.setState("stopped")
}

// Restart: stop and start again (not counted as a failure).
func (p *proc) Restart() {
	p.Stop()
	p.Start()
}

func (p *proc) loop() {
	backoff := 2 * time.Second
	for {
		p.mu.Lock()
		want := p.want
		p.mu.Unlock()
		if !want {
			<-p.kick
			continue
		}
		p.setState("starting")
		cmd, err := p.build()
		if err == nil {
			err = p.run(cmd)
		}
		p.mu.Lock()
		want = p.want
		p.mu.Unlock()
		if !want {
			p.setState("stopped")
			backoff = 2 * time.Second
			continue
		}
		msg := "exited"
		if err != nil {
			msg = err.Error()
		}
		p.mu.Lock()
		p.restarts++
		p.lastErr = msg
		p.mu.Unlock()
		p.add(fmt.Sprintf("[vrvr] %s %s; starting again in %s", p.label, msg, backoff))
		log.Printf("%s %s; restart in %s", p.name, msg, backoff)
		p.setState("failed")
		select {
		case <-time.After(backoff):
		case <-p.kick:
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (p *proc) run(cmd *exec.Cmd) error {
	hidden(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout // one stream, in order
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	p.mu.Lock()
	p.cmd, p.exited = cmd, exited
	p.mu.Unlock()
	started := time.Now()
	go func() {
		// "running" once it has stayed up a moment (the token server prints when listening,
		// the proxy too; a crash loop never gets here).
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			p.setState("running")
		}
	}()
	readLines(out, p.add)
	err = cmd.Wait()
	close(exited)
	p.mu.Lock()
	p.cmd = nil
	p.mu.Unlock()
	if time.Since(started) > 5*time.Minute {
		// it ran fine for a while: the next failure starts the backoff over
		p.mu.Lock()
		p.restarts = 0
		p.mu.Unlock()
	}
	if err != nil {
		return fmt.Errorf("exited (%v)", err)
	}
	return nil
}

func readLines(r io.Reader, f func(string)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f(sc.Text())
	}
}

type procInfo struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Since    string `json:"since"`
	Restarts int    `json:"restarts"`
}

func (p *proc) Info() procInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return procInfo{Name: p.label, State: p.state, Since: p.since.Format("15:04:05"), Restarts: p.restarts}
}

func (p *proc) State() (state, lastErr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.lastErr
}
