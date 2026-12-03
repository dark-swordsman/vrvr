package main

// The systemd backend: the resolver runs as the user units in linux/systemd-user, installed by
// Set up (setup_linux.go). The app shows
// them and starts/stops them with systemctl; closing the app leaves them running. The resolver
// switch uses the same stub manager as the Windows app (stub.go), run here and by
// vrvr-stub-watch.service (`vrvr reapply-stub`).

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

	"vrvr/dash"
)

const systemdAvailable = true

type unitInfo struct {
	id, name string
	system   bool // system unit: shown, not controlled
}

var sdUnits = []unitInfo{
	{"vrvr-proxy.service", "Proxy (vrvr-proxy)", false},
	{"vrvr-pot.service", "PO token server (vrvr-pot)", false},
	{"vrvr-stub-watch.path", "Stub watcher (vrvr-stub-watch)", false},
	{"vrvr-update.timer", "Daily update (vrvr-update)", false},
}

type systemdBackend struct {
	dash.Systemd
	paths dash.Paths
	in    installPaths

	mu       sync.Mutex
	phase    string // last update or setup result, "" for none
	updating bool
	setup    bool   // Set up / Repair or Remove is running
	job      string // which: "Set up" or "Remove"
	stubMu   sync.Mutex
}

func newSystemd() (*systemdBackend, error) {
	home := os.Getenv("HOME")
	in := linuxInstall()
	s := &systemdBackend{paths: dash.SystemdPaths(home), in: in}
	s.Systemd = dash.Systemd{Home: home, Mode: func() string { return in.stub().Want() }}
	return s, nil
}

func (s *systemdBackend) Kind() string            { return "systemd" }
func (s *systemdBackend) Paths() dash.Paths       { return s.paths }
func (s *systemdBackend) Run(ctx context.Context) {}
func (s *systemdBackend) Shutdown()               {}

// The resolver switch. The stub manager is made fresh each time: VRChat's folder may have
// appeared, and vrvr-stub-watch.service changes the same files from its own process.
func (s *systemdBackend) ResolverMode() string { return s.in.stub().Mode() }
func (s *systemdBackend) SetResolver(mode string) (string, error) {
	s.stubMu.Lock()
	defer s.stubMu.Unlock()
	m := s.in.stub()
	if m.tools == "" {
		return "", fmt.Errorf("VRChat's folder not found: start VRChat once, then Repair")
	}
	note, err := m.Set(mode)
	if b := m.Blocked(); err == nil && b != "" {
		return b, nil
	}
	return note, err
}

func (s *systemdBackend) StateAlerts() []dash.Alert {
	out := s.Systemd.StateAlerts()
	m := s.in.stub()
	if m.Want() == "ours" && m.tools != "" && m.classify(m.exePath()) == "other" {
		if name := otherResolverRunning(); name != "" {
			out = append(out, dash.NewAlert("error", "Our resolver isn't active in VRChat",
				otherResolverNote(name), "Close "+name+"; the stub watcher then puts ours back (or Repair)."))
		}
	}
	if !exists(filepath.Join(s.in.units, "vrvr-proxy.service")) {
		out = append(out, dash.NewAlert("error", "Not set up yet", "The background services aren't installed.",
			"Press Set up in the Services card: it lists what it will install before doing it."))
	}
	return out
}

func (s *systemdBackend) Settings() map[string]string {
	out := s.Systemd.Settings()
	m := s.in.stub()
	out["VRChat Tools"] = m.tools
	if m.tools == "" {
		out["VRChat Tools"] = "not found"
	}
	out["wanted resolver"] = m.Want()
	return out
}
func (s *systemdBackend) OpenLogs() (string, error) {
	return "The logs are in the journal: journalctl --user -u vrvr-proxy -u vrvr-pot -f", nil
}

// unitProps runs systemctl show for units (user or system) and returns their properties by Id.
func unitProps(system bool, ids ...string) map[string]map[string]string {
	args := []string{"show", "--timestamp=unix", "-p", "Id,LoadState,ActiveState,StateChangeTimestamp,Result"}
	if !system {
		args = append([]string{"--user"}, args...)
	}
	out, _ := exec.Command("systemctl", append(args, ids...)...).Output()
	res := map[string]map[string]string{}
	for _, block := range strings.Split(string(out), "\n\n") {
		m := map[string]string{}
		for _, l := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				m[k] = v
			}
		}
		if m["Id"] != "" {
			res[m["Id"]] = m
		}
	}
	return res
}

func since(ts string) string {
	sec, err := strconv.ParseInt(strings.TrimPrefix(ts, "@"), 10, 64)
	if err != nil || sec == 0 {
		return ""
	}
	t := time.Unix(sec, 0)
	if t.Format("2006-01-02") == time.Now().Format("2006-01-02") {
		return t.Format("15:04:05")
	}
	return t.Format("Jan 2 15:04")
}

// state maps systemd's ActiveState to the page's words; path and timer units say "active"
// (watching / scheduled) rather than "running".
func state(id string, m map[string]string) string {
	if m["LoadState"] == "not-found" {
		return "not installed"
	}
	a := m["ActiveState"]
	switch a {
	case "active":
		if strings.HasSuffix(id, ".service") {
			return "running"
		}
		return "active"
	case "activating", "reloading":
		return "starting"
	case "deactivating":
		return "stopping"
	case "inactive":
		return "stopped"
	}
	return a // failed, maintenance
}

func (s *systemdBackend) Services() []service {
	var user, sys []string
	for _, u := range sdUnits {
		if u.system {
			sys = append(sys, u.id)
		} else {
			user = append(user, u.id)
		}
	}
	props := unitProps(false, user...)
	if len(sys) > 0 {
		for k, v := range unitProps(true, sys...) {
			props[k] = v
		}
	}
	var out []service
	for _, u := range sdUnits {
		m := props[u.id]
		st := state(u.id, m)
		out = append(out, service{ID: u.id, Name: u.name, State: st, Since: since(m["StateChangeTimestamp"]),
			Control: !u.system && st != "not installed"})
	}
	return out
}

// Control runs systemctl --user <op> on one unit, or on the proxy and the token server for
// "all" (the App card's Restart button).
func (s *systemdBackend) Control(id, op string) (string, error) {
	if op != "start" && op != "stop" && op != "restart" {
		return "", fmt.Errorf("unknown operation %q", op)
	}
	ids := []string{"vrvr-proxy.service", "vrvr-pot.service"}
	if id != "all" {
		ok := false
		for _, u := range sdUnits {
			ok = ok || (u.id == id && !u.system)
		}
		if !ok {
			return "", fmt.Errorf("not a unit the app controls: %q", id)
		}
		ids = []string{id}
	}
	// --no-block: the page polls the state; a restart of the proxy can take a few seconds.
	out, err := exec.Command("systemctl", append([]string{"--user", "--no-block", op}, ids...)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("systemctl --user %s %s: %v %s", op, strings.Join(ids, " "), err, strings.TrimSpace(string(out)))
	}
	return "systemctl --user " + op + " " + strings.Join(ids, " "), nil
}

// Update runs the daily update unit now and reports its result in the phase line.
func (s *systemdBackend) Update() string {
	s.mu.Lock()
	if s.updating || s.setup {
		s.mu.Unlock()
		return "An update or Set up is already running."
	}
	s.updating, s.phase = true, "Updating (vrvr-update.service)…"
	s.mu.Unlock()
	go func() {
		err := exec.Command("systemctl", "--user", "start", "vrvr-update.service").Run()
		res := unitProps(false, "vrvr-update.service")["vrvr-update.service"]["Result"]
		msg := "Update finished " + time.Now().Format("15:04")
		if err != nil || res != "success" {
			msg = fmt.Sprintf("Update failed %s (result %s): journalctl --user -u vrvr-update", time.Now().Format("15:04"), res)
		}
		s.mu.Lock()
		s.updating, s.phase = false, msg
		s.mu.Unlock()
	}()
	return "Started vrvr-update.service; the status line above shows the result."
}

func (s *systemdBackend) Phase() string {
	s.mu.Lock()
	p, setup := s.phase, s.setup
	s.mu.Unlock()
	if setup {
		return s.job + " · " + p
	}
	if removed.Load() {
		return "Removed. Close this window to finish (its own data is deleted then)."
	}
	if !exists(filepath.Join(s.in.units, "vrvr-proxy.service")) {
		return "Not set up yet: press Set up below"
	}
	var missing []string
	for _, sv := range s.Services() {
		if sv.State == "not installed" {
			missing = append(missing, sv.ID)
		}
	}
	if len(missing) > 0 {
		return "Not fully set up, missing: " + strings.Join(missing, ", ") + " (Repair below)"
	}
	if p == "" {
		return "Background services (systemd)"
	}
	return "Background services (systemd) · " + p
}

// Versions from the dependencies' versions.json (written by Set up and the update unit, in
// their own process, so read fresh each time).
func (s *systemdBackend) Versions() map[string]string {
	v := newDeps(s.in.deps, func(string) {}).Versions()
	for k, x := range v {
		if x == "" {
			delete(v, k)
		}
	}
	if len(v) == 0 {
		v["components"] = "not installed (Set up)"
	}
	return v
}

// SetupInfo is the "setup" object in /api/status: whether the units are there (the button
// says Set up or Repair) and whether it is running.
func (s *systemdBackend) SetupInfo() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	installed := exists(filepath.Join(s.in.units, "vrvr-proxy.service"))
	return map[string]any{"installed": installed, "running": s.setup, "job": s.job, "removed": removed.Load(),
		"removable": !removed.Load() && (installed || exists(s.in.share) || exists(s.in.bin))}
}

func (s *systemdBackend) SetupPlan() any { return planSetup() }

// SetupApply makes the plan's changes in the background; the phase line shows the progress
// and the result.
func (s *systemdBackend) SetupApply() string {
	return s.runJob("Set up", func(progress func(string)) error {
		err := applySetup(context.Background(), progress)
		if err == nil {
			removed.Store(false)
		}
		return err
	})
}

func (s *systemdBackend) RemovePlan() any { return planRemove() }

// RemoveApply deletes everything Set up made (remove_linux.go); the window stays open, and
// main() sweeps what it writes meanwhile once it closes.
func (s *systemdBackend) RemoveApply() string {
	return s.runJob("Remove", func(progress func(string)) error {
		err := applyPlan(context.Background(), planRemove(), "remove", progress)
		if err == nil {
			removed.Store(true)
		}
		return err
	})
}

func (s *systemdBackend) runJob(job string, do func(progress func(string)) error) string {
	s.mu.Lock()
	if s.setup || s.updating {
		s.mu.Unlock()
		return "Set up, Remove or an update is already running."
	}
	s.setup, s.job, s.phase = true, job, "starting…"
	s.mu.Unlock()
	go func() {
		err := do(func(p string) {
			s.mu.Lock()
			s.phase = p
			s.mu.Unlock()
		})
		msg := job + " finished " + time.Now().Format("15:04")
		if err != nil {
			msg = job + " failed " + time.Now().Format("15:04") + ": " + err.Error()
			log.Printf("%s: %v", job, err)
		} else {
			log.Printf("%s: done", job)
		}
		s.mu.Lock()
		s.setup, s.phase = false, msg
		s.mu.Unlock()
	}()
	return job + " started; the status line above shows its progress."
}
