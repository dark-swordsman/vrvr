package main

// The supervisor backend: the app itself does what systemd and the shell scripts do on the
// original Linux setup, for as long as it runs:
//
//   - downloads and updates the dependencies (deps.go)
//   - puts our stub in VRChat's Tools folder, VRChat's own back when it exits (stub.go)
//   - runs vrvr-proxy and the PO token server, restarting them when they fail (supervisor.go)
//
// Everything lives in one folder (base): app/ (the scripts it carries), data/deps/,
// data/backup/, state/, cache/sabr/, logs/.

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	resolver "vrvr"
	"vrvr/dash"
)

var (
	appDir             string // <base>/app: the scripts written out at start
	proxyPort, potPort int
)

type supervisor struct {
	base, logs string
	vdir       string
	deps       *deps
	stub       *stubMgr
	proxy, pot *proc

	mu       sync.Mutex
	phase    string
	setupErr string

	stop     chan struct{}
	updating sync.Mutex
}

func newSupervisor(base, vdir string) (*supervisor, error) {
	a := &supervisor{base: base, logs: filepath.Join(base, "logs"), stop: make(chan struct{})}
	if err := killChildrenWithUs(); err != nil {
		log.Print("job object: ", err)
	}
	for name, b := range map[string][]byte{
		"vrvr-proxy.py": resolver.Proxy, "vrvr-sabr-worker.py": resolver.Worker, "vrvr-bgutil-patch.py": resolver.BgutilPatch,
	} {
		if err := writeAtomic(filepath.Join(appDir, name), b); err != nil {
			return nil, fmt.Errorf("write %s: %v", name, err)
		}
	}
	if vdir == "" {
		vdir = vrchatDir()
	}
	a.vdir = vdir
	data := filepath.Join(base, "data")
	a.deps = newDeps(filepath.Join(data, "deps"), a.setPhase)
	a.stub = newStubMgr(vdir, filepath.Join(data, "backup"), filepath.Join(base, "state"))
	a.proxy = newProc("proxy", "Proxy (vrvr-proxy)", a.logs, a.proxyCmd)
	a.pot = newProc("pot", "PO token server (bgutil)", a.logs, a.potCmd)
	a.deps.swapBgutil = func(do func() error) error {
		a.pot.Stop()
		defer a.pot.Start()
		return do()
	}
	return a, nil
}

func (a *supervisor) Kind() string { return "supervisor" }

func (a *supervisor) Paths() dash.Paths {
	return dash.Paths{
		State:        filepath.Join(a.base, "state"),
		SabrDir:      filepath.Join(a.base, "cache", "sabr"),
		VRChatLogDir: a.vdir,
	}
}

func (a *supervisor) setPhase(s string) {
	a.mu.Lock()
	a.phase = s
	a.mu.Unlock()
}

func (a *supervisor) Phase() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.phase
}

// Run: setup, then keep things running and updated until ctx ends.
func (a *supervisor) Run(ctx context.Context) {
	a.setPhase("Checking components…")
	for wait := time.Minute; ; {
		err := a.deps.Install(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		log.Print("setup: ", err)
		a.mu.Lock()
		a.setupErr = err.Error()
		a.mu.Unlock()
		a.setPhase(fmt.Sprintf("Setup failed, trying again in %s: %v", wait, err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if wait < 30*time.Minute {
			wait *= 2
		}
	}
	a.mu.Lock()
	a.setupErr = ""
	a.mu.Unlock()
	go a.stub.watch(a.stop)
	a.pot.Start()
	a.proxy.Start()
	a.setPhase("Running")
	for {
		if a.deps.UpdateDue() {
			a.update(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// Shutdown stops the programs and puts VRChat's own yt-dlp.exe back.
func (a *supervisor) Shutdown() {
	close(a.stop)
	a.stub.restore()
	a.proxy.Stop()
	a.pot.Stop()
}

func (a *supervisor) Update() string {
	go a.update(context.Background()) // not the request's: it ends with the reply
	return "Checking for updates; the status line above shows the result."
}

func (a *supervisor) update(ctx context.Context) {
	if !a.updating.TryLock() {
		return
	}
	defer a.updating.Unlock()
	a.setPhase("Checking for updates…")
	changed, err := a.deps.Update(ctx)
	switch {
	case err != nil:
		log.Print("update: ", err)
		a.setPhase("Running (update check failed: " + err.Error() + ")")
	case len(changed) > 0:
		log.Print("updated: ", strings.Join(changed, ", "))
		a.setPhase("Running (updated " + strings.Join(changed, ", ") + " " + time.Now().Format("15:04") + ")")
	default:
		a.setPhase("Running (up to date " + time.Now().Format("15:04") + ")")
	}
}

func (a *supervisor) Versions() map[string]string { return a.deps.Versions() }

func (a *supervisor) procs() map[string]*proc {
	return map[string]*proc{"proxy": a.proxy, "pot": a.pot}
}

func (a *supervisor) Services() []service {
	var out []service
	for _, p := range []*proc{a.proxy, a.pot} {
		i := p.Info()
		out = append(out, service{ID: p.name, Name: i.Name, State: i.State, Since: i.Since, Restarts: i.Restarts, Control: true})
	}
	return out
}

func (a *supervisor) Control(id, op string) (string, error) {
	var ps []*proc
	if id == "all" {
		ps = []*proc{a.proxy, a.pot}
	} else if p := a.procs()[id]; p != nil {
		ps = []*proc{p}
	} else {
		return "", fmt.Errorf("unknown service %q", id)
	}
	var names []string
	for _, p := range ps {
		names = append(names, p.label)
	}
	go func() {
		for _, p := range ps {
			switch op {
			case "start":
				p.Start()
			case "stop":
				p.Stop()
			default:
				p.Restart()
			}
		}
	}()
	return strings.ToUpper(op[:1]) + op[1:] + ": " + strings.Join(names, ", "), nil
}

func (a *supervisor) OpenLogs() (string, error) {
	if err := openFolder(a.logs); err != nil {
		return "", err
	}
	return "Opened " + a.logs, nil
}

func (a *supervisor) proxyCmd() (*exec.Cmd, error) {
	args := []string{"-I", filepath.Join(appDir, "vrvr-proxy.py"),
		"--deps", a.deps.dir, "--ytdlp", a.deps.YtDlp(), "--sabr-worker", filepath.Join(appDir, "vrvr-sabr-worker.py"),
		"--ffmpeg", a.deps.Ffmpeg(),
		"--pot-url", fmt.Sprintf("http://127.0.0.1:%d", potPort)}
	if proxyPort != 9698 {
		p := strconv.Itoa(proxyPort)
		args = append(args, "--listen", "127.0.0.1:"+p, "--listen", "[::1]:"+p, "--sabr-base", "http://localhost.youtube.com:"+p)
	}
	cmd := exec.Command(a.deps.Python(), args...)
	cmd.Env = append(os.Environ(), "VRVR_HOME="+a.base)
	if exists(a.deps.CACerts()) { // Windows: roots the system store may not have yet (deps.go)
		cmd.Env = append(cmd.Env, "SSL_CERT_FILE="+a.deps.CACerts())
	}
	return cmd, nil
}

func (a *supervisor) potCmd() (*exec.Cmd, error) {
	cmd := exec.Command(a.deps.Deno(), "run", "-A", "--sloppy-imports", "src/main.ts", "-p", strconv.Itoa(potPort), "-H", "127.0.0.1")
	cmd.Dir = a.deps.BgutilServer()
	cmd.Env = append(os.Environ(), "DENO_DIR="+a.deps.DenoCache(), "NO_COLOR=1")
	return cmd, nil
}

// dash.Host

func (a *supervisor) Lines(src string, since time.Duration) []dash.Line {
	if p := a.procs()[src]; p != nil {
		return p.Lines(since)
	}
	return nil
}

func (a *supervisor) LogHint(src string) string {
	return filepath.Join(a.logs, src+".log") + " (Open logs folder above)"
}

func (a *supervisor) ResolverMode() string                    { return a.stub.Mode() }
func (a *supervisor) SetResolver(mode string) (string, error) { return a.stub.Set(mode) }

func (a *supervisor) StateAlerts() []dash.Alert {
	var out []dash.Alert
	add := func(level, title, detail, hint string) { out = append(out, dash.NewAlert(level, title, detail, hint)) }
	a.mu.Lock()
	setupErr := a.setupErr
	a.mu.Unlock()
	if setupErr != "" {
		add("error", "Setup failed: a component couldn't be downloaded", setupErr,
			"Check the internet connection; the app tries again by itself. Details in "+filepath.Join(a.logs, "app.log"))
	}
	if b := a.stub.Blocked(); b != "" {
		level := "warn"
		if strings.Contains(b, "another video resolver") {
			level = "error"
		}
		if a.stub.Want() == "ours" {
			add(level, "Our resolver isn't active in VRChat", b, "")
		}
	}
	if a.stub.Want() == "ours" && setupErr == "" {
		for _, p := range []*proc{a.proxy, a.pot} {
			if st, lastErr := p.State(); st == "failed" {
				add("error", p.label+" keeps exiting", lastErr, "Its log: "+a.LogHint(p.name))
			}
		}
	}
	if e, at := a.deps.LastError(); e != "" && time.Since(at) < 48*time.Hour {
		add("warn", "Update check failed", e, "The installed versions keep working; it tries again in a day, or press Check for updates now.")
	}
	return out
}

func (a *supervisor) Settings() map[string]string {
	out := map[string]string{
		"app data folder": a.base,
		"VRChat Tools":    a.stub.tools,
		"wanted resolver": a.stub.Want(),
	}
	if n := a.stub.Note(); n != "" {
		out["stub"] = n
	}
	if out["VRChat Tools"] == "" {
		out["VRChat Tools"] = "not found"
	}
	return out
}
