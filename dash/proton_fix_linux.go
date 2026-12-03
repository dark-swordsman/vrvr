package dash

// Guided Proton fixes (the Proton fixes card's "Guided fixes…"): for each fix in linux/proton,
// what's missing to make it, and the fix itself where the app can do it without root. All
// optional: videos play without them (CPU decoding, no RTSP).
//
//   - proton: which Proton VRChat runs on (guidance only: Steam's own setting)
//   - nvdec:  builds vrcnvdec.c with the host's compiler and copies the host's nvcodec
//             (linux/proton/vrchat-nvdec/install.sh)
//   - glconvert: optional switch for vrcnvdec's OpenGL colour conversion: the file gl-convert in
//             the install folder (the plugin reads it when VRChat starts; no launch option)
//   - rtsp:   copies the rtsp/rtp/rtpmanager plugins from an installed Proton-RTSP
//             (linux/proton/vrchat-gst-rtsp/install.sh)
//   - launch: the launch options line with both plugin folders, merged into the current one, to
//             paste into Steam (Steam rewrites its config files while it runs, so the app doesn't)
//   - h264:   opens steam://unlockh264/

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ProtonFix is one row of the guided list.
type ProtonFix struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	State  string `json:"state"` // ok | todo | blocked | optional | manual
	Detail string `json:"detail"`
	Action string `json:"action,omitempty"` // button label; "" = nothing the app can do
	Copy   string `json:"copy,omitempty"`   // text the button copies instead of calling the app
}

func compatDirs(home string) []string {
	dirs := []string{"/usr/share/steam/compatibilitytools.d"}
	if root := steamRoot(home); root != "" {
		dirs = append([]string{filepath.Join(root, "compatibilitytools.d")}, dirs...)
	}
	return dirs
}

// protonDir finds the folder of the compatibility tool Steam calls name.
func protonDir(home, name string) string {
	for _, base := range compatDirs(home) {
		vdfs, _ := filepath.Glob(filepath.Join(base, "*/compatibilitytool.vdf"))
		for _, f := range vdfs {
			tools, _ := vdfGet(readVDF(f), "compatibilitytools", "compat_tools").(map[string]any)
			if t, ok := tools[strings.ToLower(name)].(map[string]any); ok {
				p, _ := t["install_path"].(string)
				if p == "" || p == "." {
					return filepath.Dir(f)
				}
				if filepath.IsAbs(p) {
					return p
				}
				return filepath.Join(filepath.Dir(f), p)
			}
		}
	}
	return ""
}

func vrchatProton(home string) string {
	root := steamRoot(home)
	if root == "" {
		return ""
	}
	s, _ := vdfGet(readVDF(filepath.Join(root, "config/config.vdf")),
		"InstallConfigStore", "Software", "Valve", "Steam", "CompatToolMapping", "438100", "name").(string)
	return s
}

// protonGst: the GStreamer version a Proton bundles, from libgstreamer-1.0.so.0.<minor*100+micro>.0.
func protonGst(dir string) string {
	libs, _ := filepath.Glob(filepath.Join(dir, "files/lib/x86_64-linux-gnu/libgstreamer-1.0.so.0.*"))
	for _, l := range libs {
		parts := strings.Split(strings.SplitN(filepath.Base(l), ".so.0.", 2)[1], ".")
		if n, err := strconv.Atoi(parts[0]); err == nil && n >= 100 {
			return fmt.Sprintf("1.%d.%d", n/100, n%100)
		}
	}
	return ""
}

func series(v string) string {
	p := strings.Split(v, ".")
	if len(p) < 2 {
		return v
	}
	return p[0] + "." + p[1]
}

func hostNvcodec() string {
	for _, d := range []string{"/usr/lib/gstreamer-1.0", "/usr/lib/x86_64-linux-gnu/gstreamer-1.0", "/usr/lib64/gstreamer-1.0"} {
		if p := filepath.Join(d, "libgstnvcodec.so"); fileExists(p) {
			return p
		}
	}
	return ""
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func cCompiler() string {
	for _, c := range []string{"cc", "gcc", "clang"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// distro: "arch", "debian", "fedora" or "" (from /etc/os-release ID and ID_LIKE).
func distro() string {
	b, _ := os.ReadFile("/etc/os-release")
	ids := ""
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ID="); ok {
			ids += " " + strings.Trim(v, `"`)
		}
		if v, ok := strings.CutPrefix(l, "ID_LIKE="); ok {
			ids += " " + strings.Trim(v, `"`)
		}
	}
	for _, d := range []string{"arch", "debian", "ubuntu", "fedora"} {
		if strings.Contains(" "+ids+" ", " "+d+" ") {
			if d == "ubuntu" {
				return "debian"
			}
			return d
		}
	}
	return ""
}

var buildPkgs = map[string]string{
	"arch":   "sudo pacman -S --needed gcc pkgconf gstreamer gst-plugins-bad-libs",
	"debian": "sudo apt install build-essential pkg-config libgstreamer1.0-dev gstreamer1.0-plugins-bad",
	"fedora": "sudo dnf install gcc pkgconf-pkg-config gstreamer1-devel gstreamer1-plugins-bad-free (nvcodec may need RPM Fusion's gstreamer1-plugins-bad-freeworld)",
}

func nvdecDir(home string) string { return filepath.Join(home, ".local/share/vrchat-nvdec") }
func rtspDir(home string) string {
	return filepath.Join(home, ".local/share/vrchat-gst-rtsp/gstreamer-1.0")
}

func nvdecInstalled(home string) bool {
	return len(filesPresent(nvdecDir(home), "gstreamer-1.0/libgstvrcnvdec.so", "lib/libgstnvcodec.so")) == 0
}

// VrcnvdecSrc is the plugin source this app builds (set by the app at start). Its hash, written
// next to the plugin when the app builds it, tells an installed plugin from an older one.
var VrcnvdecSrc []byte

func vrcnvdecHash() string {
	h := sha256.Sum256(VrcnvdecSrc)
	return hex.EncodeToString(h[:])
}

func nvdecHashFile(home string) string { return filepath.Join(nvdecDir(home), "vrcnvdec.sha256") }

// nvdecCurrent: the installed plugin was built by the app from the source it carries now. One
// built by an older app (or by install.sh) reads as outdated.
func nvdecCurrent(home string) bool {
	if len(VrcnvdecSrc) == 0 {
		return true
	}
	b, _ := os.ReadFile(nvdecHashFile(home))
	return strings.TrimSpace(string(b)) == vrcnvdecHash()
}

// glConvertFile: its presence turns on vrcnvdec's OpenGL colour conversion (read by the plugin
// when VRChat starts).
func glConvertFile(home string) string { return filepath.Join(nvdecDir(home), "gl-convert") }

// nvdecLogFor: the lines vrcnvdec logged for one process (~/.cache/vrcnvdec.log, "… pid N …").
func nvdecLogFor(home string, pid int) []string {
	b, _ := os.ReadFile(filepath.Join(home, ".cache/vrcnvdec.log"))
	var out []string
	tag := " pid " + strconv.Itoa(pid) + " "
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, tag) {
			out = append(out, l)
		}
	}
	return out
}

// glConvertState: "off"; "on" (VRChat not running, or no line for it yet); "active" (the
// running VRChat loaded it); "in use" (it converted video); "stale" (on, but the running VRChat
// started without it); "unavailable" (on, but Proton's GL elements are missing).
func glConvertState(home string) string {
	if !fileExists(glConvertFile(home)) {
		return "off"
	}
	pid := VRChatPID()
	if pid <= 0 {
		return "on"
	}
	lines := strings.Join(nvdecLogFor(home, pid), "\n")
	switch {
	case strings.Contains(lines, "GL colour conversion unavailable"):
		return "unavailable"
	case strings.Contains(lines, "GL colour conversion in use"):
		return "in use"
	case strings.Contains(lines, "GL colour conversion on"):
		return "active"
	case strings.Contains(lines, ": started"):
		return "stale" // the plugin ran in this VRChat without logging the switch
	}
	return "on"
}
func rtspInstalled(home string) bool {
	return len(filesPresent(rtspDir(home), "libgstrtsp.so", "libgstrtp.so", "libgstrtpmanager.so")) == 0
}

// rtspSource: an installed Proton-RTSP's GStreamer plugin folder with the three plugins.
func rtspSource(home string) string {
	for _, base := range compatDirs(home) {
		dirs, _ := filepath.Glob(filepath.Join(base, "*/files/lib/x86_64-linux-gnu/gstreamer-1.0"))
		for _, d := range dirs {
			if strings.Contains(strings.ToLower(d), "rtsp") && len(filesPresent(d, "libgstrtsp.so", "libgstrtp.so", "libgstrtpmanager.so")) == 0 {
				return d
			}
		}
	}
	return ""
}

var rankEntry = regexp.MustCompile(`^avdec_vp9:`)

// fixLaunchOptions merges the plugin folders (the installed ones) and avdec_vp9:257 (with
// NVDEC) into a launch options line, keeping everything else as it is.
func fixLaunchOptions(opts, home string, nvdec, rtsp bool) string {
	var dirs []string
	if rtsp {
		dirs = append(dirs, rtspDir(home))
	}
	if nvdec {
		dirs = append(dirs, filepath.Join(nvdecDir(home), "gstreamer-1.0"))
	}
	words := strings.Fields(opts)
	cmd := -1
	for i, w := range words {
		if w == "%command%" {
			cmd = i
			break
		}
	}
	var env, rest []string
	if cmd < 0 {
		env, rest = nil, append([]string{"%command%"}, words...) // without %command% Steam appends the words as arguments
	} else {
		env, rest = append([]string(nil), words[:cmd]...), words[cmd:]
	}
	set := func(key string, merge func(old string) string) {
		for i, w := range env {
			if k, v, ok := strings.Cut(w, "="); ok && k == key {
				env[i] = key + "=" + merge(strings.Trim(v, `"'`))
				return
			}
		}
		if v := merge(""); v != "" {
			env = append(env, key+"="+v)
		}
	}
	if len(dirs) > 0 {
		set("GST_PLUGIN_PATH", func(old string) string {
			var parts []string
			have := map[string]bool{}
			for _, p := range strings.Split(old, ":") {
				exp := p
				if strings.HasPrefix(exp, "~/") {
					exp = filepath.Join(home, exp[2:])
				}
				exp = strings.ReplaceAll(strings.ReplaceAll(exp, "${HOME}", home), "$HOME", home)
				if p != "" && !have[exp] {
					parts, have[exp] = append(parts, p), true
				}
			}
			for _, d := range dirs {
				if !have[d] {
					parts, have[d] = append(parts, d), true
				}
			}
			return strings.Join(parts, ":")
		})
	}
	if nvdec {
		set("GST_PLUGIN_FEATURE_RANK", func(old string) string {
			var parts []string
			for _, p := range strings.Split(old, ",") {
				if p != "" && !rankEntry.MatchString(p) {
					parts = append(parts, p)
				}
			}
			return strings.Join(append(parts, "avdec_vp9:257"), ",")
		})
	}
	return strings.Join(append(env, rest...), " ")
}

// ProtonFixes lists the guided fixes with their state.
func ProtonFixes(home string) []ProtonFix {
	var out []ProtonFix
	d := distro()
	tool := vrchatProton(home)
	pdir := ""
	if tool != "" {
		pdir = protonDir(home, tool)
	}

	// Proton
	pf := ProtonFix{ID: "proton", Title: "Proton for VRChat: proton-cachyos-slr"}
	cachy := protonDir(home, "proton-cachyos-slr")
	switch {
	case strings.Contains(tool, "cachyos"):
		pf.State, pf.Detail = "ok", tool
	case cachy != "":
		pf.State, pf.Detail = "manual", "Installed but not used for VRChat (now: "+orDefault(tool)+"). In Steam: VRChat → Properties → Compatibility → force proton-cachyos-slr."
	default:
		pf.State, pf.Detail = "manual", "VRChat runs on "+orDefault(tool)+". The NVDEC and RTSP fixes are made for proton-cachyos-slr's GStreamer (other Protons may decode with FFmpeg and ignore them). Install proton-cachyos-slr (CachyOS packages it; elsewhere from CachyOS's proton-cachyos releases), then pick it in VRChat → Properties → Compatibility."
	}
	out = append(out, pf)

	// NVDEC
	nf := ProtonFix{ID: "nvdec", Title: "NVDEC decoding (vrcnvdec)", Action: "Build and install"}
	var have, miss []string
	check := func(ok bool, yes, no string) {
		if ok {
			have = append(have, "✓ "+yes)
		} else {
			miss = append(miss, "✗ "+no)
		}
	}
	check(fileExists("/proc/driver/nvidia/version"), "NVIDIA driver", "an NVIDIA GPU with its proprietary driver (NVDEC is NVIDIA only)")
	nv := hostNvcodec()
	check(nv != "", "host nvcodec: "+nv, "the host's GStreamer nvcodec plugin (gst-plugins-bad)")
	cc := cCompiler()
	check(cc != "", "C compiler: "+cc, "a C compiler (gcc)")
	hostGst := ""
	if out, err := exec.Command("pkg-config", "--modversion", "gstreamer-1.0").Output(); err == nil {
		hostGst = strings.TrimSpace(string(out))
	}
	check(hostGst != "", "GStreamer headers "+hostGst, "pkg-config and the GStreamer development files")
	lines := append(have, miss...)
	pg := ""
	if pdir != "" {
		pg = protonGst(pdir)
	}
	if hostGst != "" && pg != "" && series(hostGst) != series(pg) {
		lines = append(lines, "! the host's GStreamer is "+hostGst+" and Proton's is "+pg+": the nvcodec copy may not load (VRChat then decodes on the CPU, as without the fix)")
	}
	switch {
	case len(miss) > 0:
		nf.State, nf.Action = "blocked", ""
		if h := buildPkgs[d]; h != "" && !strings.Contains(strings.Join(miss, " "), "NVIDIA") {
			lines = append(lines, "Install the missing parts, probably: "+h)
		}
	case nvdecInstalled(home) && !nvdecCurrent(home):
		nf.State, nf.Action = "todo", "Update"
		lines = append([]string{"installed in " + nvdecDir(home) + ", but older than this app's version: Update rebuilds it (safe while VRChat runs; restart VRChat afterwards)"}, lines...)
	case nvdecInstalled(home):
		nf.State, nf.Action = "ok", "Rebuild"
		lines = append([]string{"installed in " + nvdecDir(home) + " (rebuild after a host GStreamer or Proton update)"}, lines...)
	default:
		nf.State = "todo"
		lines = append([]string{"builds the plugin into " + nvdecDir(home) + " and copies the host's nvcodec next to it; safe while VRChat runs (it picks it up at its next start)"}, lines...)
	}
	nf.Detail = strings.Join(lines, "\n")
	out = append(out, nf)

	// GPU colour conversion (optional switch)
	gf := ProtonFix{ID: "glconvert", Title: "GPU colour conversion (optional)"}
	const glWhat = "Proton turns every video frame from the decoder's format into the one VRChat draws (NV12 to BGRA) on the CPU: about 1.8 CPU cores at 4K60. With this on, the NVDEC plugin does it with OpenGL on the GPU instead (about 1 core less at 4K60). NVIDIA with the NVDEC plugin only; new, so off by default."
	switch st := glConvertState(home); {
	case !nvdecInstalled(home):
		gf.State, gf.Detail = "blocked", "Needs the NVDEC plugin above. "+glWhat
	case !nvdecCurrent(home) && st == "off":
		gf.State, gf.Detail = "blocked", "Update the NVDEC plugin above first (older versions don't have it). "+glWhat
	case !nvdecCurrent(home):
		gf.State, gf.Action, gf.Detail = "todo", "Turn off", "On, but the installed NVDEC plugin is older and ignores it: Update it above, then restart VRChat."
	case st == "off":
		gf.State, gf.Action, gf.Detail = "optional", "Turn on", glWhat+" Applies from VRChat's next start; Turn off undoes it."
	default:
		gf.State, gf.Action = "ok", "Turn off"
		gf.Detail = map[string]string{
			"on":          "On. Applies from VRChat's next start.",
			"active":      "On, and the running VRChat has it (it shows once a video plays).",
			"in use":      "On, and converting video in the running VRChat.",
			"stale":       "On, but the running VRChat started before: restart VRChat.",
			"unavailable": "On, but Proton's OpenGL plugin is missing in the running VRChat, so it converts on the CPU as before. Turn it off, or report a problem.",
		}[st] + " Turn off goes back to the CPU from VRChat's next start."
		if st == "unavailable" || st == "stale" {
			gf.State = "todo"
		}
	}
	out = append(out, gf)

	// RTSP
	rf := ProtonFix{ID: "rtsp", Title: "RTSP streams (optional)"}
	src := rtspSource(home)
	switch {
	case rtspInstalled(home):
		rf.State, rf.Detail = "ok", "installed in "+rtspDir(home)
	case src != "":
		rf.State, rf.Action = "todo", "Copy the plugins"
		rf.Detail = "Only for rtsp:// streams (rare). proton-cachyos-slr lacks GStreamer's rtsp, rtp and rtpmanager plugins; copies them from " + src + " to " + rtspDir(home)
	default:
		rf.State = "optional"
		rf.Detail = "Only for rtsp:// streams (rare). Needs a Proton-RTSP build in Steam's compatibilitytools.d to copy the rtsp, rtp and rtpmanager plugins from; none is installed. Skip it unless you need RTSP."
	}
	out = append(out, rf)

	// launch options
	lf := ProtonFix{ID: "launch", Title: "VRChat launch options"}
	root := steamRoot(home)
	opts, found := "", false
	if root != "" {
		opts, found = vrchatLaunchOptions(root)
	}
	nvOK, rtOK := nvdecInstalled(home), rtspInstalled(home)
	want := fixLaunchOptions(opts, home, nvOK, rtOK)
	switch {
	case !nvOK && !rtOK:
		lf.State, lf.Detail = "blocked", "Nothing to add yet: install NVDEC (and RTSP) first."
	case found && strings.Join(strings.Fields(opts), " ") == want:
		lf.State, lf.Detail = "ok", opts
	default:
		lf.State, lf.Action, lf.Copy = "todo", "Copy the new line", want
		cur := opts
		if !found {
			cur = "(Steam's config not found)"
		} else if cur == "" {
			cur = "(empty)"
		}
		lf.Detail = "Steam rewrites its config while it runs, so paste this yourself: Steam → VRChat → Properties → General → Launch options, then restart VRChat. Your other options are kept.\nnow: " + cur + "\nnew: " + want
	}
	out = append(out, lf)

	// H.264
	hf := ProtonFix{ID: "h264", Title: "Steam's H.264 unlock", Action: "Open in Steam"}
	hf.State = "manual"
	hf.Detail = "Lets Proton games decode H.264 through Steam's licensed codec. Opens steam://unlockh264/; Steam asks to confirm. Checked while VRChat runs (the H.264 unlock row above)."
	if pid := VRChatPID(); pid > 0 {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if bytes.Contains(b, []byte("\x00STEAMVIDEOTOKEN=")) || bytes.HasPrefix(b, []byte("STEAMVIDEOTOKEN=")) {
			hf.State, hf.Action = "ok", ""
			hf.Detail = "active in the running VRChat"
		}
	}
	out = append(out, hf)
	return out
}

func orDefault(tool string) string {
	if tool == "" {
		return "Steam's default Proton"
	}
	return tool
}

// writeRename writes data to dst through a temporary name next to it: overwriting a .so that a
// running VRChat has mapped can crash it; a rename leaves the old file intact for that process.
func writeRename(dst string, data []byte, mode os.FileMode) error {
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".new")
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyRename(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeRename(dst, b, 0o755)
}

// ApplyProtonFix makes one fix (nvdec | glconvert | rtsp | h264); vrcnvdec is the plugin's C source.
func ApplyProtonFix(home, id string, vrcnvdec []byte) (string, error) {
	for _, f := range ProtonFixes(home) {
		if f.ID != id {
			continue
		}
		if f.State == "blocked" || f.Action == "" || f.Copy != "" {
			return "", fmt.Errorf("%s: nothing the app can do here (%s)", f.Title, f.State)
		}
		switch id {
		case "nvdec":
			base := nvdecDir(home)
			os.Remove(filepath.Join(base, "gstreamer-1.0/libgstnvcodec.so")) // old layout: bare nvcodec on the path breaks AVPro
			if err := copyRename(hostNvcodec(), filepath.Join(base, "lib/libgstnvcodec.so")); err != nil {
				return "", err
			}
			tmp, err := os.MkdirTemp("", "vrcnvdec")
			if err != nil {
				return "", err
			}
			defer os.RemoveAll(tmp)
			srcFile := filepath.Join(tmp, "vrcnvdec.c")
			os.WriteFile(srcFile, vrcnvdec, 0o644)
			flags, err := exec.Command("pkg-config", "--cflags", "--libs", "gstreamer-1.0").Output()
			if err != nil {
				return "", fmt.Errorf("pkg-config gstreamer-1.0: %v", err)
			}
			so := filepath.Join(tmp, "libgstvrcnvdec.so")
			args := append([]string{"-shared", "-fPIC", "-O2", "-Wall", "-o", so, srcFile}, strings.Fields(string(flags))...)
			if out, err := exec.Command(cCompiler(), args...).CombinedOutput(); err != nil {
				return "", fmt.Errorf("build failed: %v\n%s", err, strings.TrimSpace(string(out)))
			}
			if err := copyRename(so, filepath.Join(base, "gstreamer-1.0/libgstvrcnvdec.so")); err != nil {
				return "", err
			}
			if err := writeRename(nvdecHashFile(home), []byte(vrcnvdecHash()+"\n"), 0o644); err != nil {
				return "", err
			}
			return "Built vrcnvdec into " + base + "; restart VRChat to use it (and paste the launch options line below if it's still to do).", nil
		case "glconvert":
			if fileExists(glConvertFile(home)) {
				if err := os.Remove(glConvertFile(home)); err != nil {
					return "", err
				}
				return "GPU colour conversion off; restart VRChat to apply.", nil
			}
			if err := os.WriteFile(glConvertFile(home), nil, 0o644); err != nil {
				return "", err
			}
			return "GPU colour conversion on; restart VRChat to apply.", nil
		case "rtsp":
			src := rtspSource(home)
			for _, p := range []string{"libgstrtsp.so", "libgstrtp.so", "libgstrtpmanager.so"} {
				if err := copyRename(filepath.Join(src, p), filepath.Join(rtspDir(home), p)); err != nil {
					return "", err
				}
			}
			return "Copied the RTSP plugins to " + rtspDir(home) + "; next: the launch options.", nil
		case "h264":
			cmd := exec.Command("xdg-open", "steam://unlockh264/")
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "ELECTRON_RUN_AS_NODE=") { // Steam misbehaves with it set
					cmd.Env = append(cmd.Env, kv)
				}
			}
			if err := cmd.Start(); err != nil {
				return "", err
			}
			go cmd.Wait()
			return "Asked Steam to open its H.264 unlock; confirm it there.", nil
		}
	}
	return "", fmt.Errorf("unknown fix %q", id)
}
