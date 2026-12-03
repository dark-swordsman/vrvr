package dash

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Systemd is the shared part of the Host for the Linux setup in linux/systemd-user: journald
// logs and systemctl states. The app (cmd/vrvr, systemd backend) adds the
// resolver switch, which Mode reads.
type Systemd struct {
	Home string
	Mode func() string // the resolver mode: ours | vrchat | other | unset
}

var units = map[string]string{"proxy": "vrvr-proxy", "pot": "vrvr-pot"}

func (s Systemd) Lines(src string, since time.Duration) []Line {
	out, _ := exec.Command("journalctl", "--user", "-u", units[src], "--since",
		fmt.Sprintf("-%ds", int(since.Seconds())), "--no-pager", "-o", "short-iso").Output()
	var lines []Line
	for _, l := range strings.Split(string(out), "\n") {
		sp := strings.IndexByte(l, ' ')
		i := strings.Index(l, "]: ")
		if sp < 0 || i < 0 {
			continue
		}
		t, err := time.Parse(time.RFC3339, l[:sp])
		if err != nil {
			continue
		}
		lines = append(lines, Line{t, StripProxyTime(l[i+3:])})
	}
	return lines
}

func (s Systemd) LogHint(src string) string { return "journalctl --user -u " + units[src] }

// unitStates returns ActiveState per user unit.
func unitStates(units ...string) map[string]string {
	out, _ := exec.Command("systemctl", append([]string{"--user", "show", "-p", "Id,ActiveState"}, units...)...).Output()
	st, id := map[string]string{}, ""
	for _, l := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(l, "Id="); ok {
			id = v
		} else if v, ok := strings.CutPrefix(l, "ActiveState="); ok {
			st[id] = v
		}
	}
	return st
}

func (s Systemd) StateAlerts() []Alert {
	var out []Alert
	add := func(level, title, detail, hint string) { out = append(out, NewAlert(level, title, detail, hint)) }
	st := unitStates("vrvr-proxy.service", "vrvr-pot.service", "vrvr-stub-watch.path", "vrvr-update.service")
	if s.Mode() == "ours" {
		for _, u := range []string{"vrvr-proxy.service", "vrvr-pot.service"} {
			if st[u] != "active" {
				add("error", u+" is not running", "state: "+st[u], "systemctl --user status "+u+"; journalctl --user -u "+u)
			}
		}
		if st["vrvr-stub-watch.path"] != "active" {
			add("warn", "Stub watcher is off", "vrvr-stub-watch.path: "+st["vrvr-stub-watch.path"],
				"If VRChat restores its own yt-dlp.exe, nothing puts our stub back. Repair in the Services card, or systemctl --user enable --now vrvr-stub-watch.path")
		}
	}
	if glConvertState(s.Home) == "unavailable" {
		add("warn", "GPU colour conversion isn't working", "GPU colour conversion is on, but Proton's OpenGL plugin is missing in the running VRChat; video is converted on the CPU as before",
			"Nothing breaks. Turn it off (Settings & tools → Proton fixes → Guided fixes…), and use Report a problem so it can be looked at.")
	}
	if pid := VRChatPID(); pid > 0 && strings.Contains(strings.Join(nvdecLogFor(s.Home, pid), "\n"), "videoconvert not found") {
		add("error", "VRChat can't convert video (vrcnvdec)", "the NVDEC plugin found no GStreamer videoconvert in Proton",
			"Videos may show no picture. Update or Rebuild the NVDEC plugin (Guided fixes…), restart VRChat, and use Report a problem if it stays.")
	}
	if st["vrvr-update.service"] == "failed" {
		add("warn", "Daily dependency update failed", "vrvr-update.service: failed",
			"journalctl --user -u vrvr-update; the installed versions keep working. Update now in the Services card tries again.")
	}
	return out
}

func (s Systemd) Settings() map[string]string {
	out := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(s.Home, ".config/systemd/user/vrvr-proxy.service")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "ExecStart=") {
				out["vrvr-proxy"] = strings.TrimPrefix(l, "ExecStart=")
			}
		}
	}
	out["resolver mode"] = s.Mode()
	out["GPU colour conversion"] = glConvertState(s.Home)
	return out
}

// SystemdPaths are the Linux setup's folders (the proxy's defaults; VRChat in whichever Steam
// library has it, see VRChatDir).
func SystemdPaths(home string) Paths {
	return Paths{
		State:        filepath.Join(home, ".local/state/vrvr"),
		SabrDir:      filepath.Join(home, ".cache/vrvr/sabr"),
		VRChatLogDir: VRChatDir(home),
		NvdecLog:     filepath.Join(home, ".cache/vrcnvdec.log"),
	}
}
