package main

// Set up / Repair (Linux): installs and fixes the systemd setup from the app itself, so it needs
// no checkout of the repo. Everything it writes is in the user's home, no root:
//
//	~/.local/bin/vrvr             this app (the units call it)
//	~/.local/share/applications/, icons/        start menu entry and icon
//	~/.local/share/vrvr/app/      the proxy, SABR worker and bgutil patch (embedded)
//	~/.local/share/vrvr/data/deps dependencies (deps.go): yt-dlp, SABR build, deno, bgutil
//	~/.local/share/vrvr/data/backup  VRChat's own yt-dlp.exe (stub.go)
//	~/.local/share/vrvr/state/resolver  wanted resolver: ours | vrchat
//	~/.config/systemd/user/                     the units (linux/systemd-user, embedded) and drop-ins
//
// planSetup compares all of that with what this binary carries and lists the changes; the page
// shows the list and applySetup makes them. Both are also on the command line:
// `vrvr setup` (list) and `setup -yes` (apply). The units' helpers are
// `vrvr update-deps` and `reapply-stub`.

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	resolver "vrvr"
	"vrvr/dash"
)

type installPaths struct {
	home, bin, share, app, deps, backup, state, units, desktop, icon string
}

func linuxInstall() installPaths {
	home := os.Getenv("HOME")
	share := filepath.Join(home, ".local/share/vrvr")
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	return installPaths{
		home:    home,
		bin:     filepath.Join(home, ".local/bin/vrvr"),
		share:   share,
		app:     filepath.Join(share, "app"),
		deps:    filepath.Join(share, "data/deps"),
		backup:  filepath.Join(share, "data/backup"),
		state:   filepath.Join(share, "state"),
		units:   filepath.Join(cfg, "systemd/user"),
		desktop: filepath.Join(home, ".local/share/applications/vrvr.desktop"),
		icon:    filepath.Join(home, ".local/share/icons/hicolor/scalable/apps/vrvr.svg"),
	}
}

func (in installPaths) stub() *stubMgr {
	return newStubMgr(dash.VRChatDir(in.home), in.backup, in.state)
}

// The units Set up enables, in start order.
var setupUnits = []string{"vrvr-pot.service", "vrvr-proxy.service", "vrvr-stub-watch.path", "vrvr-update.timer"}

type setupStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	State  string `json:"state"`  // ok | change | blocked | info
	Detail string `json:"detail"` // what it changes, or why it can't
	apply  func(r *setupRun) error
}

type setupPlan struct {
	Steps     []setupStep `json:"steps"`
	Changes   int         `json:"changes"`
	Blocked   bool        `json:"blocked"`   // a requirement is missing: Apply is refused
	Installed bool        `json:"installed"` // the units are there (the button says Repair)
}

type setupRun struct {
	ctx      context.Context
	in       installPaths
	progress func(string)
	restart  bool // the proxy's or token server's files changed
}

// file is one file Set up keeps equal to what the app carries.
type file struct {
	path string
	data []byte
	mode os.FileMode
}

func (f file) current() bool {
	b, err := os.ReadFile(f.path)
	return err == nil && bytes.Equal(b, f.data)
}

func (f file) write() error {
	os.MkdirAll(filepath.Dir(f.path), 0o755)
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, f.data, f.mode); err != nil {
		return err
	}
	os.Chmod(tmp, f.mode)
	return os.Rename(tmp, f.path)
}

// filesStep: one step that writes whichever of files differ ("new" or "update" per file).
func filesStep(id, title string, files []file, onWrite func(r *setupRun)) setupStep {
	var lines []string
	var todo []file
	for _, f := range files {
		if f.current() {
			continue
		}
		todo = append(todo, f)
		verb := "update"
		if !exists(f.path) {
			verb = "new"
		}
		lines = append(lines, verb+": "+tildify(f.path))
	}
	st := setupStep{ID: id, Title: title, State: "ok", Detail: "up to date"}
	if len(todo) > 0 {
		st.State, st.Detail = "change", strings.Join(lines, "\n")
		st.apply = func(r *setupRun) error {
			for _, f := range todo {
				if err := f.write(); err != nil {
					return err
				}
			}
			if onWrite != nil {
				onWrite(r)
			}
			return nil
		}
	}
	return st
}

func tildify(p string) string {
	if h := os.Getenv("HOME"); h != "" && strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}

func sysctl(args ...string) (string, error) {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

var pyVersion = regexp.MustCompile(`Python (\d+)\.(\d+)`)

func planSetup() setupPlan {
	in := linuxInstall()
	var p setupPlan
	add := func(s setupStep) { p.Steps = append(p.Steps, s) }

	// requirements
	var miss, notes []string
	if out, err := exec.Command("python3", "--version").CombinedOutput(); err != nil {
		miss = append(miss, "python3 (3.11 or newer): install it with your package manager")
	} else if m := pyVersion.FindStringSubmatch(string(out)); m != nil {
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		if major < 3 || major == 3 && minor < 11 {
			miss = append(miss, "python3 is "+m[0]+", needs 3.11 or newer")
		}
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		miss = append(miss, "ffmpeg: install it with your package manager")
	}
	if _, err := sysctl("show-environment"); err != nil {
		miss = append(miss, "a systemd user session (systemctl --user doesn't answer)")
	}
	vrchat := dash.VRChatDir(in.home)
	if vrchat == "" {
		notes = append(notes, "VRChat's folder wasn't found in any Steam library: start VRChat once (under Proton), then Repair to put the stub in")
	}
	req := setupStep{ID: "requirements", Title: "Requirements", State: "ok", Detail: "python3, ffmpeg, systemd user session; VRChat in " + tildify(vrchat)}
	if len(miss) > 0 {
		req.State, req.Detail, p.Blocked = "blocked", "Missing:\n"+strings.Join(miss, "\n"), true
	} else if len(notes) > 0 {
		req.State, req.Detail = "info", strings.Join(notes, "\n")
	}
	add(req)

	// an older install: carried over first, so its units are gone before ours start
	if s, ok := migrateStep(in); ok {
		add(s)
	}

	// this app in ~/.local/bin
	self, _ := os.Executable()
	self, _ = filepath.EvalSymlinks(self)
	if self != in.bin {
		if b, err := os.ReadFile(self); err == nil {
			add(filesStep("app", "This app in ~/.local/bin (the services call it)", []file{{in.bin, b, 0o755}}, nil))
		}
	} else {
		add(setupStep{ID: "app", Title: "This app in ~/.local/bin (the services call it)", State: "ok", Detail: "running from there"})
	}

	desktop := bytes.Replace(resolver.Desktop, []byte("\nExec=vrvr\n"), []byte("\nExec="+in.bin+"\n"), 1)
	add(filesStep("menu", "Start menu entry", []file{{in.desktop, desktop, 0o644}, {in.icon, resolver.Icon, 0o644}}, nil))

	add(filesStep("programs", "Proxy and SABR worker", []file{
		{filepath.Join(in.app, "vrvr-proxy.py"), resolver.Proxy, 0o644},
		{filepath.Join(in.app, "vrvr-sabr-worker.py"), resolver.Worker, 0o644},
		{filepath.Join(in.app, "vrvr-bgutil-patch.py"), resolver.BgutilPatch, 0o644},
	}, func(r *setupRun) { r.restart = true }))

	depsDir, moved := in.deps, ""
	if o := findOldInstall(in); o.movesDeps(in) {
		depsDir, moved = filepath.Join(o.share, "data/deps"), ", moved there from the older install"
	}
	d := newDeps(depsDir, func(string) {})
	if m := d.Missing(); len(m) > 0 {
		add(setupStep{ID: "deps", Title: "Dependencies", State: "change",
			Detail: "download into " + tildify(in.deps) + ": " + strings.Join(m, ", ") + "\n(a few hundred MB, a few minutes; checked against the releases' SHA-256 sums)",
			apply: func(r *setupRun) error {
				usePatch(r.in)
				d := newDeps(r.in.deps, r.progress)
				r.restart = true
				return d.Install(r.ctx)
			}})
	} else {
		add(setupStep{ID: "deps", Title: "Dependencies", State: "ok", Detail: "all in " + tildify(in.deps) + moved + "; updated daily by vrvr-update.timer"})
	}

	// units and drop-ins
	var files []file
	fs.WalkDir(resolver.Units, "linux/systemd-user", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			b, _ := resolver.Units.ReadFile(p)
			files = append(files, file{filepath.Join(in.units, e.Name()), b, 0o644})
		}
		return nil
	})
	if vrchat != "" {
		files = append(files, file{filepath.Join(in.units, "vrvr-stub-watch.path.d/vrchat.conf"),
			[]byte("[Path]\nPathChanged=" + filepath.Join(vrchat, "Tools/yt-dlp.exe") + "\n"), 0o644})
	}
	units := filesStep("units", "systemd user units", files, func(r *setupRun) { r.restart = true })
	if units.apply != nil {
		prev := units.apply
		units.apply = func(r *setupRun) error {
			if err := prev(r); err != nil {
				return err
			}
			_, err := sysctl("daemon-reload")
			return err
		}
	}
	add(units)
	p.Installed = exists(filepath.Join(in.units, "vrvr-proxy.service"))

	// enabled and running
	var off []string
	for _, u := range setupUnits {
		if u == "vrvr-stub-watch.path" && vrchat == "" {
			continue
		}
		en, _ := sysctl("is-enabled", u)
		ac, _ := sysctl("is-active", u)
		if en != "enabled" || ac != "active" {
			off = append(off, u+" ("+en+", "+ac+")")
		}
	}
	svc := setupStep{ID: "services", Title: "Services enabled and running", State: "ok", Detail: strings.Join(setupUnits, ", ")}
	changesBefore := 0
	for _, s := range p.Steps {
		if s.State == "change" && (s.ID == "programs" || s.ID == "units" || s.ID == "deps") {
			changesBefore++
		}
	}
	if len(off) > 0 || changesBefore > 0 && p.Installed {
		var lines []string
		if len(off) > 0 {
			lines = append(lines, "enable and start: "+strings.Join(off, ", "))
		}
		if changesBefore > 0 && p.Installed {
			lines = append(lines, "restart vrvr-proxy and vrvr-pot to load the new files (a playing video may stutter)")
		}
		svc.State, svc.Detail = "change", strings.Join(lines, "\n")
		svc.apply = func(r *setupRun) error {
			var want []string
			for _, u := range setupUnits {
				if u != "vrvr-stub-watch.path" || dash.VRChatDir(r.in.home) != "" {
					want = append(want, u)
				}
			}
			if out, err := sysctl(append([]string{"enable", "--now"}, want...)...); err != nil {
				return fmt.Errorf("systemctl --user enable --now: %v %s", err, out)
			}
			if r.restart {
				if out, err := sysctl("restart", "vrvr-pot.service", "vrvr-proxy.service"); err != nil {
					return fmt.Errorf("systemctl --user restart: %v %s", err, out)
				}
			}
			if vrchat != "" {
				sysctl("restart", "vrvr-stub-watch.path") // picks up a changed path
			}
			return nil
		}
	}
	add(svc)

	// our stub in VRChat's Tools folder
	m := in.stub()
	stub := setupStep{ID: "stub", Title: "Our stub as VRChat's yt-dlp.exe", State: "ok"}
	switch mode := m.Mode(); {
	case vrchat == "":
		stub.State, stub.Detail = "info", "skipped until VRChat's folder exists"
	case m.Want() != "ours":
		stub.State, stub.Detail = "info", "the Resolver switch is on VRChat's own; switch it to Ours to use this"
	case m.classify(m.exePath()) == "ours":
		stub.Detail = "in place"
	case mode == "other" && otherResolverRunning() != "":
		stub.State, stub.Detail = "info", otherResolverNote(otherResolverRunning())+"; close it, then Repair"
	default:
		what := map[string]string{"vrchat": "VRChat's own", "other": "another program's", "unset": "missing"}[mode]
		if m.classify(m.exePath()) == "ours-old" {
			what = "an older version of ours"
		}
		stub.State = "change"
		stub.Detail = "write yt-dlp.exe (now: " + what + ") in " + tildify(m.tools) + "; VRChat's own is kept in " + tildify(in.backup) + " and goes back when you switch the Resolver to VRChat's own"
		stub.apply = func(r *setupRun) error {
			m := r.in.stub()
			if err := m.apply(); err != nil {
				return err
			}
			if b := m.Blocked(); b != "" {
				return fmt.Errorf("%s", b)
			}
			return nil
		}
	}
	add(stub)

	for _, s := range p.Steps {
		if s.State == "change" {
			p.Changes++
		}
	}
	return p
}

// The install before the rename to vrvr (2026-12): app vrc-video-resolver, units vrcvc-proxy,
// vrc-pot, vrc-stub-watch and vrc-resolver-update, files in ~/.local/share/vrc-video-resolver and
// ~/.local/state/{vrcvc-proxy,vrc-video-resolver}. Before that (until 2026-12-03) a hand-made
// setup with bash scripts kept its state in ~/.local/share/vrc-video-resolver directly.
type oldInstall struct {
	share, bin, desktop, icon string
	unitFiles, unitDirs       []string // present ones only
	states                    []string // old state folders to empty into newState
	newState                  string
}

var oldUnitFiles = []string{"vrcvc-proxy.service", "vrc-pot.service", "vrc-stub-watch.path", "vrc-stub-watch.service",
	"vrc-resolver-update.service", "vrc-resolver-update.timer"}

func findOldInstall(in installPaths) oldInstall {
	o := oldInstall{
		share:    filepath.Join(in.home, ".local/share/vrc-video-resolver"),
		bin:      filepath.Join(in.home, ".local/bin/vrc-video-resolver"),
		desktop:  filepath.Join(in.home, ".local/share/applications/vrc-video-resolver.desktop"),
		icon:     filepath.Join(in.home, ".local/share/icons/hicolor/scalable/apps/vrc-video-resolver.svg"),
		newState: filepath.Join(in.home, ".local/state/vrvr"),
	}
	for _, u := range oldUnitFiles {
		if exists(filepath.Join(in.units, u)) {
			o.unitFiles = append(o.unitFiles, u)
		}
	}
	for _, d := range []string{"vrc-stub-watch.path.d", "vrcvc-proxy.service.d"} {
		if exists(filepath.Join(in.units, d)) {
			o.unitDirs = append(o.unitDirs, d)
		}
	}
	for _, d := range []string{".local/state/vrcvc-proxy", ".local/state/vrc-video-resolver"} {
		if exists(filepath.Join(in.home, d)) {
			o.states = append(o.states, filepath.Join(in.home, d))
		}
	}
	return o
}

// movesDeps: the migration moves the old dependencies into place (no new download).
func (o oldInstall) movesDeps(in installPaths) bool {
	return exists(filepath.Join(o.share, "data")) && !exists(filepath.Join(in.share, "data"))
}

// migrateStep carries an older install over to vrvr: it stops and removes the old units, moves
// the dependencies, VRChat's saved yt-dlp.exe, the settings and the logs, and removes the old
// app with its start menu entry. Whatever else is left is listed, never deleted.
func migrateStep(in installPaths) (setupStep, bool) {
	o := findOldInstall(in)
	oldMode := filepath.Join(o.share, "mode")
	oldOrig := filepath.Join(o.share, "vrchat-original.exe")
	want := filepath.Join(in.state, "resolver")
	backup := filepath.Join(in.backup, "vrchat-yt-dlp.exe")
	moves := [][2]string{}
	for _, d := range []string{"data", "state"} {
		if from, to := filepath.Join(o.share, d), filepath.Join(in.share, d); exists(from) && !exists(to) {
			moves = append(moves, [2]string{from, to})
		}
	}
	var olds []string
	for _, f := range []string{o.bin, o.desktop, o.icon} {
		if exists(f) {
			olds = append(olds, f)
		}
	}

	var do []string
	if len(o.unitFiles) > 0 || len(o.unitDirs) > 0 {
		do = append(do, "stop and remove the old units: "+strings.Join(append(slices.Clone(o.unitFiles), o.unitDirs...), ", "))
	}
	for _, m := range moves {
		do = append(do, "move "+tildify(m[0])+" to "+tildify(m[1]))
	}
	for _, st := range o.states {
		do = append(do, "move the settings and logs in "+tildify(st)+" to "+tildify(o.newState))
	}
	if len(olds) > 0 {
		do = append(do, "remove the old app, start menu entry and icon: "+strings.Join(mapTildify(olds), ", "))
	}
	carryMode := exists(oldMode) && !exists(want) && !exists(filepath.Join(o.share, "state/resolver"))
	if carryMode {
		do = append(do, "carry over the resolver choice from "+tildify(oldMode))
	}
	carryOrig := exists(oldOrig) && !exists(backup) && !exists(filepath.Join(o.share, "data/backup/vrchat-yt-dlp.exe"))
	if carryOrig {
		do = append(do, "copy VRChat's yt-dlp.exe from "+tildify(oldOrig))
	}

	var left []string
	for _, p := range []string{
		filepath.Join(in.home, ".local/bin/vrcvc-proxy"), filepath.Join(in.home, ".local/bin/vrc-sabr-worker"),
		filepath.Join(in.home, ".local/bin/vrc-video-resolver-ctl"), filepath.Join(in.home, ".local/bin/vrc-resolver-deps"),
		o.share, filepath.Join(in.home, ".cache/vrcvc-proxy"),
		filepath.Join(in.home, ".local/state/vrcvc-proxy"), filepath.Join(in.home, ".local/state/vrc-video-resolver"),
	} {
		if _, err := os.Lstat(p); err == nil {
			left = append(left, tildify(p))
		}
	}
	if len(do) == 0 && len(left) == 0 {
		return setupStep{}, false
	}
	s := setupStep{ID: "migrate", Title: "Older install (before the rename to vrvr)", State: "info"}
	lines := slices.Clone(do)
	if len(left) > 0 {
		lines = append(lines, "no longer used, left alone (delete what remains of them when everything works): "+strings.Join(left, ", "))
	}
	s.Detail = strings.Join(lines, "\n")
	if len(do) == 0 {
		return s, true
	}
	s.State = "change"
	s.apply = func(r *setupRun) error {
		if len(o.unitFiles) > 0 {
			var en []string
			for _, u := range o.unitFiles {
				if !strings.HasSuffix(u, ".service") || u == "vrcvc-proxy.service" || u == "vrc-pot.service" {
					en = append(en, u)
				}
			}
			sysctl(append([]string{"disable", "--now"}, en...)...)
			sysctl("stop", "vrc-stub-watch.service", "vrc-resolver-update.service")
			for _, u := range o.unitFiles {
				if err := os.Remove(filepath.Join(r.in.units, u)); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
		for _, d := range o.unitDirs {
			if err := os.RemoveAll(filepath.Join(r.in.units, d)); err != nil {
				return err
			}
		}
		if len(o.unitFiles) > 0 || len(o.unitDirs) > 0 {
			sysctl("daemon-reload")
			sysctl("reset-failed")
		}
		for _, m := range moves {
			if err := os.MkdirAll(filepath.Dir(m[1]), 0o755); err != nil {
				return err
			}
			if err := os.Rename(m[0], m[1]); err != nil {
				return err
			}
		}
		for _, st := range o.states {
			if err := os.MkdirAll(o.newState, 0o755); err != nil {
				return err
			}
			entries, _ := os.ReadDir(st)
			for _, e := range entries {
				to := filepath.Join(o.newState, e.Name())
				if !exists(to) {
					if err := os.Rename(filepath.Join(st, e.Name()), to); err != nil {
						return err
					}
				}
			}
			os.Remove(st) // only when empty
		}
		for _, f := range olds {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if carryMode {
			mode := "vrchat"
			if strings.TrimSpace(readFile(oldMode)) == "ours" {
				mode = "ours"
			}
			if err := writeAtomic(want, []byte(mode+"\n")); err != nil {
				return err
			}
		}
		if carryOrig {
			return copyFile(oldOrig, backup)
		}
		return nil
	}
	return s, true
}

func mapTildify(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = tildify(p)
	}
	return out
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// applySetup makes the plan's changes in order; it stops at the first failure.
func applySetup(ctx context.Context, progress func(string)) error {
	return applyPlan(ctx, planSetup(), "setup", progress)
}

// applyPlan makes a Set up or Remove plan's changes in order, stopping at the first failure.
func applyPlan(ctx context.Context, p setupPlan, what string, progress func(string)) error {
	if p.Blocked {
		return fmt.Errorf("requirements missing: see the Requirements step")
	}
	r := &setupRun{ctx: ctx, in: linuxInstall(), progress: progress}
	for _, s := range p.Steps {
		if s.State != "change" || s.apply == nil {
			continue
		}
		progress(s.Title + "…")
		log.Printf("%s: %s", what, s.Title)
		if err := s.apply(r); err != nil {
			return fmt.Errorf("%s: %w", s.Title, err)
		}
	}
	return nil
}

// subcommand runs the command-line helpers; ok is false for a normal app start.
func subcommand(args []string) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	log.SetFlags(0)
	switch args[0] {
	case "setup", "remove":
		fl := flag.NewFlagSet(args[0], flag.ExitOnError)
		yes := fl.Bool("yes", false, "make the changes (without it: only list them)")
		fl.Parse(args[1:])
		plan := planSetup
		if args[0] == "remove" {
			plan = planRemove
		}
		p := plan()
		for _, s := range p.Steps {
			fmt.Printf("[%s] %s\n", s.State, s.Title)
			for _, l := range strings.Split(s.Detail, "\n") {
				if l != "" {
					fmt.Println("    " + l)
				}
			}
		}
		if !*yes {
			if p.Changes > 0 {
				fmt.Printf("\n%d change(s); run `%s %s -yes` to make them.\n", p.Changes, filepath.Base(os.Args[0]), args[0])
			}
			return 0, true
		}
		if p.Changes == 0 {
			fmt.Println("\nNothing to do.")
			return 0, true
		}
		last := ""
		err := applyPlan(context.Background(), p, args[0], func(s string) {
			// download progress: one line per file
			key, _, _ := strings.Cut(s, ":")
			if key != last {
				fmt.Println(s)
			}
			last = key
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, args[0]+" failed:", err)
			return 1, true
		}
		fmt.Println("done")
		return 0, true
	case "update-deps":
		return updateDeps(), true
	case "reapply-stub":
		m := linuxInstall().stub()
		if err := m.apply(); err != nil {
			log.Print(err)
			return 1, true
		}
		if b := m.Blocked(); b != "" {
			log.Print(b)
		} else if n := m.Note(); n != "" {
			log.Print(n)
		}
		return 0, true
	}
	return 0, false
}

// updateDeps is vrvr-update.service: fetch what's missing, then update. The token
// server is stopped while its folder is replaced.
// usePatch points the dependency code at the bgutil patch in the install's app folder
// (deps.go runs <appDir>/vrvr-bgutil-patch.py), writing it when missing or outdated.
func usePatch(in installPaths) {
	appDir = in.app
	f := file{filepath.Join(in.app, "vrvr-bgutil-patch.py"), resolver.BgutilPatch, 0o644}
	if !f.current() {
		f.write()
	}
}

func updateDeps() int {
	in := linuxInstall()
	usePatch(in)
	d := newDeps(in.deps, func(s string) {
		if !strings.HasPrefix(s, "Downloading") {
			log.Print(s)
		}
	})
	d.swapBgutil = func(do func() error) error {
		running, _ := sysctl("is-active", "vrvr-pot.service")
		if running == "active" {
			sysctl("stop", "vrvr-pot.service")
			defer sysctl("start", "vrvr-pot.service")
		}
		return do()
	}
	ctx := context.Background()
	if err := d.Install(ctx); err != nil {
		log.Print("install: ", err)
		return 1
	}
	changed, err := d.Update(ctx)
	if err != nil {
		log.Print("update: ", err)
		return 1
	}
	if len(changed) == 0 {
		log.Print("up to date")
	} else {
		log.Print("updated: ", strings.Join(changed, ", "))
	}
	// the app itself: notify only (updates.go)
	stateDir := filepath.Join(in.home, ".local/state/vrvr")
	s := checkUpdate(ctx, stateDir, false)
	log.Print(updateMessage(s))
	notifyUpdate(stateDir, s)
	for k, v := range d.Versions() {
		if v != "" && !slices.Contains([]string{"python", "ffmpeg"}, k) {
			log.Printf("%s: %s", k, v)
		}
	}
	return 0
}

// The guided Proton fixes (dash/proton_fix_linux.go); one at a time.
var protonMu sync.Mutex

func init() { dash.VrcnvdecSrc = resolver.Vrcnvdec }

func protonFixes() (any, error) { return dash.ProtonFixes(os.Getenv("HOME")), nil }
func applyProtonFix(id string) (string, error) {
	if !protonMu.TryLock() {
		return "", fmt.Errorf("another fix is running")
	}
	defer protonMu.Unlock()
	log.Printf("proton fix: %s", id)
	msg, err := dash.ApplyProtonFix(os.Getenv("HOME"), id, resolver.Vrcnvdec)
	if err != nil {
		log.Printf("proton fix %s: %v", id, err)
	}
	return msg, err
}
