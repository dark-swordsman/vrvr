package main

// Remove (Linux): the mirror of Set up. planRemove lists what it would delete, applyPlan does
// it, in this order: VRChat's own yt-dlp.exe back (while its saved copy still exists), the units
// stopped and removed, then the files. Left alone and only listed: the Proton fixes (VRChat's
// launch options point at them) and an older install's leftovers.
//
// The open window keeps writing into ~/.local/share/vrvr (WebKit's own data) and the app into
// ~/.local/state/vrvr (update checks), so after a Remove from the window main() sweeps both
// again once the window has closed (finishRemove).

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// removed is set after a successful Remove from the window; main() then calls finishRemove.
var removed atomic.Bool

func dirSize(p string) int64 {
	var n int64
	filepath.WalkDir(p, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if i, err := e.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// removeDirs: the folders Remove deletes whole (also swept again by finishRemove).
func (in installPaths) removeDirs() []string {
	return []string{in.share, filepath.Join(in.home, ".local/state/vrvr"), filepath.Join(in.home, ".cache/vrvr"),
		filepath.Join(in.home, ".local/share/vrvr-standalone")}
}

// unitFiles: our unit files and drop-in folders that exist.
func (in installPaths) unitFiles() []string {
	var out []string
	for _, n := range []string{"vrvr-proxy.service", "vrvr-pot.service", "vrvr-stub-watch.path", "vrvr-stub-watch.service",
		"vrvr-update.service", "vrvr-update.timer", "vrvr-stub-watch.path.d", "vrvr-proxy.service.d", "vrvr-pot.service.d"} {
		if p := filepath.Join(in.units, n); exists(p) {
			out = append(out, p)
		}
	}
	return out
}

func planRemove() setupPlan {
	in := linuxInstall()
	var p setupPlan
	add := func(s setupStep) { p.Steps = append(p.Steps, s) }
	p.Installed = exists(filepath.Join(in.units, "vrvr-proxy.service"))

	// 1. VRChat's own yt-dlp.exe back
	m := in.stub()
	backup := filepath.Join(in.backup, "vrchat-yt-dlp.exe")
	st := setupStep{ID: "stub", Title: "VRChat's own yt-dlp.exe back", State: "ok"}
	switch cur := m.classify(m.exePath()); {
	case m.tools == "":
		st.State, st.Detail = "info", "VRChat's folder wasn't found; if our stub turns up in VRChat's Tools folder later, delete yt-dlp.exe there (VRChat restores its own when it starts)"
	case cur == "ours" || cur == "ours-old":
		st.State = "change"
		if exists(backup) {
			st.Detail = "copy " + tildify(backup) + " to " + tildify(m.exePath())
		} else {
			st.Detail = "no saved copy of VRChat's: delete our " + tildify(m.exePath()) + "; VRChat restores its own when it starts"
		}
		if exists(filepath.Join(m.tools, "yt-dlp-original.exe")) {
			st.Detail += "\ndelete " + tildify(filepath.Join(m.tools, "yt-dlp-original.exe"))
		}
		st.apply = func(r *setupRun) error {
			if _, err := r.in.stub().Set("vrchat"); err != nil {
				return err
			}
			return nil
		}
	case cur == "vrchat":
		st.Detail = "VRChat's own is in place"
		if o := filepath.Join(m.tools, "yt-dlp-original.exe"); exists(o) {
			st.State, st.Detail = "change", "VRChat's own is in place; delete our leftover "+tildify(o)
			st.apply = func(r *setupRun) error { return os.Remove(o) }
		}
	default:
		st.State, st.Detail = "info", "yt-dlp.exe there isn't ours (now: "+cur+"); left alone"
	}
	add(st)

	// 2. the units
	units := in.unitFiles()
	us := setupStep{ID: "units", Title: "Background services", State: "ok", Detail: "none installed"}
	if len(units) > 0 {
		us.State = "change"
		us.Detail = "stop and disable " + strings.Join(setupUnits, ", ") + "\ndelete " + strings.Join(mapTildify(units), ", ")
		us.apply = func(r *setupRun) error {
			sysctl(append([]string{"disable", "--now"}, setupUnits...)...)
			sysctl("stop", "vrvr-update.service", "vrvr-stub-watch.service")
			for _, u := range r.in.unitFiles() {
				if err := os.RemoveAll(u); err != nil {
					return err
				}
			}
			sysctl("daemon-reload")
			sysctl("reset-failed")
			return nil
		}
	}
	add(us)

	// 3. folders
	var lines []string
	var dirs []string
	for _, d := range in.removeDirs() {
		if !exists(d) {
			continue
		}
		dirs = append(dirs, d)
		what := map[string]string{
			in.share: "the proxy scripts, downloaded components, VRChat's saved yt-dlp.exe, the Resolver choice, the window's own data",
			filepath.Join(in.home, ".local/state/vrvr"):            "settings of the switches, the app log, update check result, test results",
			filepath.Join(in.home, ".cache/vrvr"):                  "restream media",
			filepath.Join(in.home, ".local/share/vrvr-standalone"): "test data from -standalone runs",
		}[d]
		lines = append(lines, "delete "+tildify(d)+" ("+humanSize(dirSize(d))+": "+what+")")
	}
	fd := setupStep{ID: "files", Title: "Programs, components, settings and logs", State: "ok", Detail: "nothing left"}
	if len(dirs) > 0 {
		fd.State, fd.Detail = "change", strings.Join(lines, "\n")
		fd.apply = func(r *setupRun) error {
			for _, d := range dirs {
				if err := os.RemoveAll(d); err != nil {
					return err
				}
			}
			return nil
		}
	}
	add(fd)

	// 4. start menu entry, icon and the app
	var files []string
	for _, f := range []string{in.desktop, in.icon, in.bin} {
		if exists(f) {
			files = append(files, f)
		}
	}
	af := setupStep{ID: "app", Title: "Start menu entry and the app", State: "ok", Detail: "not installed"}
	if len(files) > 0 {
		af.State, af.Detail = "change", "delete "+strings.Join(mapTildify(files), ", ")
		if self, _ := os.Executable(); self == in.bin {
			af.Detail += "\n(this window keeps working until you close it)"
		}
		af.apply = func(r *setupRun) error {
			for _, f := range files {
				if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		}
	}
	add(af)

	// left alone: the Proton fixes and an older install
	var proton []string
	for _, d := range []string{".local/share/vrchat-nvdec", ".local/share/vrchat-gst-rtsp"} {
		if p := filepath.Join(in.home, d); exists(p) {
			proton = append(proton, tildify(p))
		}
	}
	if len(proton) > 0 {
		add(setupStep{ID: "proton", Title: "Proton fixes (left alone)", State: "info",
			Detail: "VRChat's launch options point at " + strings.Join(proton, " and ") +
				". To remove them too: take the GST_* entries out of VRChat's launch options in Steam, then delete them."})
	}
	if s, ok := migrateStep(in); ok {
		var old []string
		for _, l := range strings.Split(s.Detail, "\n") {
			if _, rest, ok := strings.Cut(l, "left alone (delete what remains of them when everything works): "); ok {
				old = append(old, rest)
			}
		}
		if len(old) > 0 {
			add(setupStep{ID: "old", Title: "Older install (left alone)", State: "info", Detail: "no longer used, delete by hand: " + strings.Join(old, ", ")})
		}
	}
	for _, s := range p.Steps {
		if s.State == "change" {
			p.Changes++
		}
	}
	return p
}

// finishRemove deletes what the open window and the app wrote after Remove (WebKit's data,
// update-check.json). Called by main() once the window has closed.
func finishRemove() {
	if !removed.Load() {
		return
	}
	for _, d := range linuxInstall().removeDirs() {
		os.RemoveAll(d)
	}
}
