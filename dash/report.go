package dash

// Bug reports: one text with what a developer needs (versions, system, services, alerts, the
// recent logs), scrubbed of personal data before the page even sees it. The page shows it for
// review and editing; nothing leaves the PC unless the person copies or saves it themselves.
//
// Scrub removes: the home folder and user name, the host name, e-mail addresses, IP addresses
// (except loopback), YouTube tokens and cookies (PO tokens, visitor data, signatures, session
// cookies, Authorization headers), googlevideo links (they carry the IP and signatures), the
// share id (si=) and search terms (pp=) YouTube adds to links, Steam and VRChat account ids, and
// any other long token-like string. With hideVideos the video ids become <video 1>, <video 2>….

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// AppLog is the app's own log file (set by the app; "" for none).
var AppLog string

var (
	reEmail    = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	reIPv4     = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)
	reIPv6     = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){2,7}(?::|[0-9a-f]{1,4})(?:[0-9a-f:]*)`)
	reGV       = regexp.MustCompile(`(?i)https?://[\w.-]*googlevideo\.com[^\s"'<>]*`)
	reGVItag   = regexp.MustCompile(`(?i)[?&/]itag[=/](\d+)`)
	reSecretKV = regexp.MustCompile(`(?i)\b(po_?token|integrity_?token|visitor_?data|visitor_?id|visitorData|signature|access_token|refresh_token|api_?key|SAPISID|APISID|HSID|SSID|SID|LOGIN_INFO|VISITOR_INFO1_LIVE|VISITOR_PRIVACY_METADATA|YSC|PREF|__Secure-[\w-]+)(["']?\s*[:=]\s*["']?)([^\s&"',;)\]}]+)`)
	reURLKV    = regexp.MustCompile(`([?&](?:pot|sig|lsig|n|si|pp|ei|ip|key|token|sid)=)[^\s&"'#:]+`)
	reCookieH  = regexp.MustCompile(`(?im)^(.*\b(?:set-)?cookie\s*:\s*).*$`)
	reAuthH    = regexp.MustCompile(`(?i)\b(authorization\s*:\s*|bearer\s+)\S+`)
	reSteamID  = regexp.MustCompile(`\b7656119\d{10}\b`)
	reUserdata = regexp.MustCompile(`(?i)(userdata[/\\])\d+`)
	reVRCUser  = regexp.MustCompile(`\busr_[0-9a-f-]{36}\b`)
	reLong     = regexp.MustCompile(`[A-Za-z0-9_\-+/%=]{40,}`)
	reHex      = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	reHomeLin  = regexp.MustCompile(`/home/[^/\s"']+`)
	reHomeWin  = regexp.MustCompile(`(?i)([A-Z]:[\\/]+Users[\\/]+)[^\\/\s"']+`)
	reVideoID  = regexp.MustCompile(`([?&]v=|youtu\.be/|/shorts/|/embed/|/live/|POT for |extracted |sabr |"id":")([A-Za-z0-9_-]{11})\b`)
)

// Scrub removes personal and account data from a report or log text (see the package comment
// above). It errs on the side of removing too much.
func Scrub(s string, hideVideos bool) string {
	if h, _ := os.UserHomeDir(); len(h) > 1 {
		s = strings.ReplaceAll(s, h, "~")
	}
	s = reHomeLin.ReplaceAllString(s, "/home/<user>")
	s = reHomeWin.ReplaceAllString(s, "${1}<user>")
	s = reCookieH.ReplaceAllString(s, "${1}<cookies removed>")
	s = reAuthH.ReplaceAllString(s, "${1}<removed>")
	s = reGV.ReplaceAllStringFunc(s, func(u string) string {
		out := "https://<video server>.googlevideo.com/<link removed>"
		if m := reGVItag.FindStringSubmatch(u); m != nil {
			out += " (itag " + m[1] + ")"
		}
		return out
	})
	s = reSecretKV.ReplaceAllString(s, "${1}${2}<removed>")
	s = reURLKV.ReplaceAllString(s, "${1}<removed>")
	s = reEmail.ReplaceAllString(s, "<email>")
	s = reIPv4.ReplaceAllStringFunc(s, func(ip string) string {
		m := reIPv4.FindStringSubmatch(ip)
		for _, o := range m[1:] {
			if len(o) > 1 && o[0] == '0' {
				return ip // a version or date, not an address
			}
			var n int
			fmt.Sscan(o, &n)
			if n > 255 {
				return ip
			}
		}
		if m[1] == "127" || ip == "0.0.0.0" {
			return ip
		}
		return "<ip>"
	})
	s = reIPv6.ReplaceAllStringFunc(s, func(ip string) string {
		if strings.Count(ip, ":") < 3 && !strings.Contains(ip, "::") {
			return ip // a time of day like 05:12:33
		}
		if ip == "::1" || strings.Trim(ip, ":") == "" {
			return ip
		}
		return "<ip>"
	})
	s = reSteamID.ReplaceAllString(s, "<steam id>")
	s = reUserdata.ReplaceAllString(s, "${1}<id>")
	s = reVRCUser.ReplaceAllString(s, "<vrchat user>")
	s = reLong.ReplaceAllStringFunc(s, func(t string) string {
		if reHex.MatchString(t) || strings.Count(t, "/") > 1 ||
			!strings.ContainsAny(t, "abcdefghijklmnopqrstuvwxyz") || !strings.ContainsAny(t, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			return t // a checksum, a path, an ENV_NAME=1
		}
		return "<token removed>"
	})
	for _, name := range []string{userName(), hostName()} {
		if len(name) >= 3 {
			s = regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(name)+`\b`).ReplaceAllString(s, "<user>")
		}
	}
	if hideVideos {
		ids := map[string]string{}
		s = reVideoID.ReplaceAllStringFunc(s, func(m string) string {
			p := reVideoID.FindStringSubmatch(m)
			id := p[2]
			if ids[id] == "" {
				ids[id] = fmt.Sprintf("<video %d>", len(ids)+1)
			}
			return p[1] + ids[id]
		})
	}
	return s
}

func userName() string {
	if u, err := user.Current(); err == nil {
		return filepath.Base(u.Username) // DOMAIN\name on Windows
	}
	return ""
}

// hostName, unless it is a generic one (the distribution's name, localhost) that also names
// things in the logs.
func hostName() string {
	h, _ := os.Hostname()
	if strings.Contains(strings.ToLower(osName()+" archlinux localhost steamdeck"), strings.ToLower(h)) {
		return ""
	}
	return h
}

// osName: the distribution or Windows version, plus kernel/build.
func osName() string {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("cmd", "/c", "ver").Output()
		return strings.TrimSpace(string(out))
	}
	name := "Linux"
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				name = strings.Trim(v, `"`)
			}
		}
	}
	k, _ := exec.Command("uname", "-r").Output()
	return name + ", kernel " + strings.TrimSpace(string(k)) + ", " + os.Getenv("XDG_CURRENT_DESKTOP") + " " + os.Getenv("XDG_SESSION_TYPE")
}

func gpuName() string {
	out, err := exec.Command("nvidia-smi", "--query-gpu=name,driver_version", "--format=csv,noheader").Output()
	if err != nil {
		return "no NVIDIA GPU found (nvidia-smi)"
	}
	return strings.TrimSpace(string(out)) + " (driver)"
}

// jsonLine: compact JSON with & and < > left as they are (so links stay readable and scrubbable).
func jsonLine(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(v)
	return strings.TrimSpace(b.String())
}

func tailFile(p string, n int) []string {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return tail(strings.Split(strings.TrimRight(string(b), "\n"), "\n"), n)
}

// Report builds the scrubbed report: a short summary (for the issue's text) and the full text
// with logs (to attach).
func Report(hideVideos bool) (summary, full string) {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("VR Video Resolver report, %s", time.Now().Format("2006-01-02 15:04 MST"))
	if m, ok := appInfo().(map[string]any); ok {
		w("App: %v (%v backend)", m["version"], m["backend"])
		w("Components: %s", jsonLine(m["deps"]))
		w("Services: %s", jsonLine(m["procs"]))
		if m["phase"] != "" {
			w("Status: %v", m["phase"])
		}
	}
	w("System: %s, %s/%s", osName(), runtime.GOOS, runtime.GOARCH)
	w("GPU: %s", gpuName())
	w("Resolver: %s", host.ResolverMode())
	w("Controls: %s", jsonLine(controls()))
	var al []string
	for _, a := range alerts() {
		al = append(al, fmt.Sprintf("- [%s] %s (%dx, last %s): %s", a.Level, a.Title, a.N, a.Last, a.Detail))
	}
	if len(al) == 0 {
		al = []string{"none"}
	}
	w("\nAlerts:\n%s", strings.Join(al, "\n"))
	if np := nowPlaying(); np != nil {
		w("\nLast video: %s", jsonLine(np))
	}
	summary = b.String()

	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		w("\n## %s\n%s", title, strings.Join(lines, "\n"))
	}
	var pc []string
	for _, c := range protonChecks() {
		pc = append(pc, jsonLine(c))
	}
	section("Proton fixes", pc)
	var st []string
	for k, v := range settings() {
		st = append(st, k+": "+v)
	}
	section("Settings in effect", st)
	var ev []string
	for _, e := range playbackEvents() {
		ev = append(ev, jsonLine(e))
	}
	section("Playback events", ev)
	logLines := func(src string, n int) []string {
		var out []string
		for _, l := range host.Lines(src, time.Hour) {
			out = append(out, l.T.Format("15:04:05")+" "+l.Msg)
		}
		return tail(out, n)
	}
	section("Proxy log (last hour)", logLines("proxy", 500))
	section("Token server log (last hour)", logLines("pot", 150))
	if AppLog != "" {
		section("App log", tailFile(AppLog, 150))
	}
	if paths.NvdecLog != "" {
		section("vrcnvdec log", tailFile(paths.NvdecLog, 30))
	}
	return Scrub(summary, hideVideos), Scrub(b.String(), hideVideos)
}

func handleReport(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sum, full := Report(r.URL.Query().Get("hide") == "1")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"summary": sum, "full": full})
}
