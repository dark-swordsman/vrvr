package dash

// The Proton fixes card: whether the pieces in linux/proton are installed and whether VRChat
// is started with them. Read-only; the card's "Guided fixes…" (proton_fix_linux.go) fixes them.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProtonCheck is one row of the Proton fixes card.
type ProtonCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | bad | unknown
	Value  string `json:"value"`
	Hint   string `json:"hint,omitempty"`
}

var (
	protonMu  sync.Mutex
	protonAt  time.Time
	protonOut []ProtonCheck
)

// protonChecks, re-read at most every 10 s (the page polls every second).
func protonChecks() []ProtonCheck {
	protonMu.Lock()
	defer protonMu.Unlock()
	if protonOut == nil || time.Since(protonAt) > 10*time.Second {
		protonOut, protonAt = readProtonChecks(os.Getenv("HOME")), time.Now()
	}
	return protonOut
}

func readVDF(path string) map[string]any {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseVDF(string(b))
}

// vrchatLaunchOptions from the most recently written localconfig.vdf (the logged-in account).
func vrchatLaunchOptions(root string) (string, bool) {
	files, _ := filepath.Glob(filepath.Join(root, "userdata/*/config/localconfig.vdf"))
	var newest string
	var at time.Time
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(at) {
			newest, at = f, fi.ModTime()
		}
	}
	if newest == "" {
		return "", false
	}
	v, _ := vdfGet(readVDF(newest), "UserLocalConfigStore", "Software", "Valve", "Steam", "apps", "438100", "LaunchOptions").(string)
	return v, true
}

// envAssignments: the KEY=VALUE words of a launch options line (before %command%), with ~
// and $HOME expanded as the shell Steam runs them in would.
func envAssignments(opts, home string) map[string]string {
	out := map[string]string{}
	for _, w := range strings.Fields(opts) {
		if w == "%command%" {
			break
		}
		k, v, ok := strings.Cut(w, "=")
		if !ok || k == "" || strings.ContainsAny(k, "/~$") {
			continue
		}
		v = strings.Trim(v, `"'`)
		v = strings.ReplaceAll(v, "$HOME", home)
		v = strings.ReplaceAll(v, "${HOME}", home)
		var parts []string
		for _, p := range strings.Split(v, ":") {
			if strings.HasPrefix(p, "~/") {
				p = filepath.Join(home, p[2:])
			}
			parts = append(parts, p)
		}
		out[k] = strings.Join(parts, ":")
	}
	return out
}

func filesPresent(dir string, names ...string) (missing []string) {
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			missing = append(missing, n)
		}
	}
	return missing
}

func readProtonChecks(home string) []ProtonCheck {
	var out []ProtonCheck
	add := func(name, status, value, hint string) {
		out = append(out, ProtonCheck{name, status, value, hint})
	}
	nvdecDir, rtspDir := nvdecDir(home), rtspDir(home)
	const fixHint = "Guided fixes… below"

	// Proton version VRChat runs on
	root := steamRoot(home)
	tool := ""
	if root != "" {
		tool, _ = vdfGet(readVDF(filepath.Join(root, "config/config.vdf")),
			"InstallConfigStore", "Software", "Valve", "Steam", "CompatToolMapping", "438100", "name").(string)
	}
	switch {
	case root == "":
		add("Proton", "unknown", "Steam's config not found", "")
	case tool == "":
		add("Proton", "warn", "Steam's default (none set for VRChat)", "The fixes are made for proton-cachyos-slr: VRChat → Properties → Compatibility")
	case strings.Contains(tool, "cachyos"):
		add("Proton", "ok", tool, "")
	default:
		add("Proton", "warn", tool, "The NVDEC and RTSP fixes are made for proton-cachyos-slr's GStreamer (VRChat → Properties → Compatibility); GE-Proton 11 decodes with FFmpeg and ignores them")
	}

	// plugins
	if m := filesPresent(nvdecDir, "gstreamer-1.0/libgstvrcnvdec.so", "lib/libgstnvcodec.so"); len(m) > 0 {
		add("NVDEC plugin (vrcnvdec)", "bad", "missing: "+strings.Join(m, ", "), fixHint)
	} else if !nvdecCurrent(home) {
		add("NVDEC plugin (vrcnvdec)", "warn", "installed in "+nvdecDir+", but older than this app's version", "Guided fixes… below → Update, then restart VRChat")
	} else {
		add("NVDEC plugin (vrcnvdec)", "ok", "installed in "+nvdecDir, "")
	}
	switch st := glConvertState(home); st {
	case "off":
		add("GPU colour conversion", "unknown", "off (optional: about 1 CPU core less at 4K60)", fixHint)
	case "in use":
		add("GPU colour conversion", "ok", "on, converting video in the running VRChat", "")
	case "active", "on":
		add("GPU colour conversion", "ok", "on", "")
	case "stale":
		add("GPU colour conversion", "warn", "on, but the running VRChat started without it", "Restart VRChat")
	case "unavailable":
		add("GPU colour conversion", "warn", "on, but Proton's OpenGL plugin is missing: converting on the CPU", "Turn it off in Guided fixes…, or report a problem")
	}
	rtspOK := rtspInstalled(home)
	if !rtspOK {
		add("RTSP plugins", "unknown", "not installed (optional: only rtsp:// streams)", fixHint)
	} else {
		add("RTSP plugins", "ok", "installed in "+rtspDir, "")
	}

	// launch options as Steam has them
	const optsHint = "Steam → VRChat → Properties → Launch options; Guided fixes… below has the line to paste"
	var want map[string]string
	opts, found := "", false
	if root != "" {
		opts, found = vrchatLaunchOptions(root)
	}
	if !found {
		add("Launch options (Steam)", "unknown", "localconfig.vdf not found", optsHint)
	} else {
		want = envAssignments(opts, home)
		var probs []string
		pp := ":" + want["GST_PLUGIN_PATH"] + ":"
		if !strings.Contains(pp, ":"+filepath.Join(nvdecDir, "gstreamer-1.0")+":") {
			probs = append(probs, "GST_PLUGIN_PATH lacks the vrcnvdec folder")
		}
		if rtspOK && !strings.Contains(pp, ":"+rtspDir+":") {
			probs = append(probs, "GST_PLUGIN_PATH lacks the RTSP folder")
		}
		if !strings.Contains(want["GST_PLUGIN_FEATURE_RANK"], "avdec_vp9:257") {
			probs = append(probs, "GST_PLUGIN_FEATURE_RANK should have avdec_vp9:257 (with :MAX the CPU decoder beats NVDEC for VP9)")
		}
		v := opts
		if v == "" {
			v = "(empty)"
		}
		if len(probs) > 0 {
			add("Launch options (Steam)", "warn", v+"\n→ "+strings.Join(probs, "; "), optsHint)
		} else {
			add("Launch options (Steam)", "ok", v, "")
		}
	}

	// what the running game got
	pid := VRChatPID()
	if pid <= 0 {
		add("Running VRChat got", "unknown", "VRChat not running", "")
		add("H.264 unlock", "unknown", "checked while VRChat runs (STEAMVIDEOTOKEN)", "")
		return out
	}
	env := map[string]string{}
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	for _, kv := range strings.Split(string(b), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	var diff []string
	for _, k := range []string{"GST_PLUGIN_PATH", "GST_PLUGIN_FEATURE_RANK"} {
		if want != nil && env[k] != want[k] {
			diff = append(diff, k+"="+env[k])
		}
	}
	got := "GST_PLUGIN_PATH=" + env["GST_PLUGIN_PATH"] + " GST_PLUGIN_FEATURE_RANK=" + env["GST_PLUGIN_FEATURE_RANK"]
	switch {
	case want == nil:
		add("Running VRChat got", "unknown", got, "")
	case len(diff) > 0:
		add("Running VRChat got", "warn", "differs from Steam's launch options: "+strings.Join(diff, " "), "Restart VRChat to pick up the launch options")
	default:
		add("Running VRChat got", "ok", "the same GStreamer settings as the launch options", "")
	}
	if env["STEAMVIDEOTOKEN"] != "" {
		add("H.264 unlock", "ok", "STEAMVIDEOTOKEN set", "")
	} else {
		add("H.264 unlock", "bad", "no STEAMVIDEOTOKEN: H.264 videos fail with \"codec not supported\"", "Run once: steam steam://unlockh264/ then restart VRChat")
	}
	return out
}
