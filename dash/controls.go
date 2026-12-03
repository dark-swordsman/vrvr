// Controls and playback events for the dashboard.
//
// Controls (POST, page only):
//   - quality: writes <state>/quality (auto | hls | mp4); vrvr-proxy reads it on every
//     lookup, so it applies from the next video load. The old "sabr" (Restream) reads as auto.
//   - force: writes <state>/force-height (off | 1440 | 2160); raises the player's height cap so
//     the SABR restream goes above it (quality auto, AVPro only).
//   - resolver: Host.SetResolver("ours" | "vrchat").
//   - cookies: writes <state>/cookies (off | firefox; cookies.go), read by vrvr-proxy on every lookup.
//
// Playback events: player waits, failed segments and stalls from the proxy's log, and video
// errors, retries and resolved links from VRChat's newest output_log.
package dash

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var qualityFile, forceFile string // set by Init

func readTrim(path, def string) string {
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return def
	}
	return strings.TrimSpace(string(b))
}

// qualitySetting is what the proxy uses: auto, hls or mp4 (anything else, such as the old
// "sabr", is auto there too).
func qualitySetting() string {
	switch q := readTrim(qualityFile, "auto"); q {
	case "hls", "mp4":
		return q
	}
	return "auto"
}

func controls() map[string]string {
	return map[string]string{
		"quality":  qualitySetting(),
		"force":    readTrim(forceFile, "off"),
		"resolver": host.ResolverMode(),
		"cookies":  cookieSetting(),
		"firefox":  FirefoxProfile(),
	}
}

// sameOrigin blocks other web pages from posting to the dash: a cross-site request carries a
// foreign Origin, and the custom header forces a CORS preflight that this server never answers.
func sameOrigin(r *http.Request) bool {
	if r.Method != http.MethodPost || r.Header.Get("X-Vrc-Dash") != "1" {
		return false
	}
	o := r.Header.Get("Origin")
	// The desktop app's window (Wails/WebView2) has its own origin for the same page.
	return o == "" || o == "http://"+r.Host || o == "http://wails.localhost" || o == "wails://wails"
}

// SameOrigin is sameOrigin for the app's own POST routes.
func SameOrigin(r *http.Request) bool { return sameOrigin(r) }

func handleControl(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req struct{ Quality, Force, Resolver, Cookies string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	out := ""
	switch req.Quality {
	case "":
	case "auto", "hls", "mp4":
		os.MkdirAll(filepath.Dir(qualityFile), 0o755)
		if err := os.WriteFile(qualityFile, []byte(req.Quality+"\n"), 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = "quality set to " + req.Quality
	default:
		http.Error(w, "unknown quality", http.StatusBadRequest)
		return
	}
	switch req.Force {
	case "":
	case "off", "1440", "2160":
		os.MkdirAll(filepath.Dir(forceFile), 0o755)
		if err := os.WriteFile(forceFile, []byte(req.Force+"\n"), 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = "force resolution set to " + req.Force
	default:
		http.Error(w, "unknown force height", http.StatusBadRequest)
		return
	}
	switch req.Cookies {
	case "":
	case "off", "firefox":
		os.MkdirAll(filepath.Dir(cookiesFile), 0o755)
		if err := os.WriteFile(cookiesFile, []byte(req.Cookies+"\n"), 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = "YouTube cookies " + map[string]string{"off": "off", "firefox": "from Firefox"}[req.Cookies]
	default:
		http.Error(w, "unknown cookies setting", http.StatusBadRequest)
		return
	}
	switch req.Resolver {
	case "":
	case "ours", "vrchat":
		var err error
		out, err = host.SetResolver(req.Resolver)
		if err != nil {
			http.Error(w, out+"\n"+err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "unknown resolver", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"result": out, "controls": controls()})
}

type event struct {
	T     string `json:"t"`     // HH:MM:SS
	Src   string `json:"src"`   // proxy | vrchat
	Level string `json:"level"` // error | warn | info
	Msg   string `json:"msg"`
	N     int    `json:"n"` // repeats folded into this line
}

var (
	proxyWait  = regexp.MustCompile(`served after|read again|waited [0-9.]+ s|stalled|FAILED|503 |worker error|not relayed`)
	vrcLine    = regexp.MustCompile(`^(\d{4}\.\d\d\.\d\d) (\d\d:\d\d:\d\d) (\w+)\s+-\s+(.*)$`)
	vrcVideo   = regexp.MustCompile(`\[Video Playback\]|\[AVProVideo\]|USharpVideo|ProTV|VideoTXL|iwaSync|\[VideoPlayer`)
	colorTag   = regexp.MustCompile(`</?color[^>]*>`)
	resolvedTo = regexp.MustCompile(`URL '([^']*)' resolved to '([^']*)'`)
	itag       = regexp.MustCompile(`[?&]itag=(\d+)`)
)

func proxyEvents() []event {
	var ev []event
	for _, l := range host.Lines("proxy", 30*time.Minute) {
		msg := l.Msg
		if !proxyWait.MatchString(msg) {
			continue
		}
		level := "warn"
		if strings.Contains(msg, "FAILED") || strings.Contains(msg, "503 ") || strings.Contains(msg, "error") {
			level = "error"
		}
		ev = append(ev, event{T: l.T.Format("15:04:05"), Src: "proxy", Level: level, Msg: msg})
	}
	return ev
}

// describe turns a resolved media link into what kind of stream VRChat got.
func describe(link string) string {
	switch {
	case strings.Contains(link, "/hls-relay/"):
		return "HLS via relay"
	case strings.Contains(link, "/sabr/"):
		return "SABR restream"
	case strings.Contains(link, "/manifest/"):
		return "HLS (direct)"
	case strings.HasPrefix(link, "rtsp"):
		return "RTSP"
	}
	if m := itag.FindStringSubmatch(link); m != nil {
		if m[1] == "18" {
			return "360p MP4 (itag 18)"
		}
		return "itag " + m[1]
	}
	if len(link) > 80 {
		link = link[:80] + "…"
	}
	return link
}

func vrchatEvents() []event {
	logs, _ := filepath.Glob(filepath.Join(paths.VRChatLogDir, "output_log_*.txt"))
	if paths.VRChatLogDir == "" || len(logs) == 0 {
		return nil
	}
	sort.Strings(logs) // names carry the start time
	f, err := os.Open(logs[len(logs)-1])
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 2<<20 {
		f.Seek(-2<<20, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	cutoff := time.Now().Add(-30 * time.Minute).Format("2006.01.02 15:04:05")
	var ev []event
	for _, l := range strings.Split(string(b), "\n") {
		m := vrcLine.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil || m[1]+" "+m[2] < cutoff || !vrcVideo.MatchString(m[4]) {
			continue
		}
		msg := colorTag.ReplaceAllString(m[4], "")
		level := ""
		switch m[3] {
		case "Error":
			level = "error"
		case "Warning":
			level = "warn"
		default:
			switch {
			case resolvedTo.MatchString(msg):
				r := resolvedTo.FindStringSubmatch(msg)
				msg, level = "resolved "+r[1]+" → "+describe(r[2]), "info"
			case strings.Contains(msg, "Retrying") || strings.Contains(msg, "Started video load"):
				level = "info"
			}
		}
		if level == "" {
			continue
		}
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		ev = append(ev, event{T: m[2], Src: "vrchat", Level: level, Msg: msg})
	}
	return ev
}

// playbackEvents merges both sources by time and folds repeats of the same line.
func playbackEvents() []event {
	ev := append(proxyEvents(), vrchatEvents()...)
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].T < ev[j].T })
	var out []event
	for _, e := range ev {
		e.N = 1
		if n := len(out); n > 0 && out[n-1].Src == e.Src && out[n-1].Msg == e.Msg {
			out[n-1].N++
			out[n-1].T = e.T
			continue
		}
		out = append(out, e)
	}
	if len(out) > 40 {
		out = out[len(out)-40:]
	}
	return out
}

// nowPlaying describes the newest video VRChat opened: what kind of stream, resolution, frame
// rate and codec. Resolution comes from AVPro's "Using playback path" line when there is one;
// frame rate and codec from the proxy's journal (relay "opened: itag", SABR "ready:") or the itag.
var (
	openingRe   = regexp.MustCompile(`\[AVProVideo\] Opening (\S+)`)
	pathRe      = regexp.MustCompile(`Using playback path: (\S+) \((\d+)x(\d+)@`)
	relayID     = regexp.MustCompile(`/hls-relay/([0-9a-f]+)/`)
	sabrID      = regexp.MustCompile(`/sabr/([^/]+)/`)
	relayOpen   = regexp.MustCompile(`opened: itag (\S+) \(([^)]*)\)`)
	sabrReady   = regexp.MustCompile(`ready: (\S+) (\S+) (\d+)x(\d+)@(\d+)`)
	labelRe     = regexp.MustCompile(`^(\d+)p(\d+)$`)
	progressive = map[string][2]string{"18": {"360p30", "H.264 + AAC"}, "22": {"720p30", "H.264 + AAC"}}
)

func nowPlaying() map[string]string {
	logs, _ := filepath.Glob(filepath.Join(paths.VRChatLogDir, "output_log_*.txt"))
	if paths.VRChatLogDir == "" || len(logs) == 0 {
		return nil
	}
	sort.Strings(logs)
	f, err := os.Open(logs[len(logs)-1])
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 4<<20 {
		f.Seek(-4<<20, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	var link, page, at, path, w, h string
	for _, l := range strings.Split(string(b), "\n") {
		m := vrcLine.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil {
			continue
		}
		if r := resolvedTo.FindStringSubmatch(m[4]); r != nil {
			link, page, at, path, w, h = r[2], r[1], m[2], "Unity player (or not opened yet)", "", ""
		}
		if o := openingRe.FindStringSubmatch(m[4]); o != nil {
			link, at, path, w, h = o[1], m[2], "AVPro", "", ""
		}
		if p := pathRe.FindStringSubmatch(m[4]); p != nil {
			path, w, h = "AVPro "+p[1], p[2], p[3]
		}
	}
	if link == "" {
		return nil
	}
	out := map[string]string{"since": at, "source": describe(link), "player": path}
	if id := youtubeID(page); id != "" {
		out["video"] = id
	} else if page != "" {
		out["page"] = page
	}
	if w != "" {
		out["resolution"] = w + "×" + h
	}
	setLabel := func(label string) {
		if m := labelRe.FindStringSubmatch(label); m != nil {
			if out["resolution"] == "" {
				out["resolution"] = m[1] + "p"
			}
			out["fps"] = m[2]
		}
	}
	journal := func(id string) string {
		var b strings.Builder
		for _, l := range host.Lines("proxy", 12*time.Hour) {
			if strings.Contains(l.Msg, id) {
				b.WriteString(l.Msg + "\n")
			}
		}
		return b.String()
	}
	switch {
	case relayID.MatchString(link):
		if m := relayOpen.FindStringSubmatch(journal(relayID.FindStringSubmatch(link)[1])); m != nil {
			out["format"] = "itag " + m[1]
			out["codec"] = "H.264 + AAC"
			setLabel(m[2])
		}
	case sabrID.MatchString(link):
		if m := sabrReady.FindStringSubmatch(journal(sabrID.FindStringSubmatch(link)[1])); m != nil {
			out["format"] = "itag " + m[1]
			out["codec"] = strings.ToUpper(m[2])
			out["fps"] = m[5]
			if out["resolution"] == "" {
				out["resolution"] = m[3] + "×" + m[4]
			}
		}
	default:
		if m := itag.FindStringSubmatch(link); m != nil {
			out["format"] = "itag " + m[1]
			if p, ok := progressive[m[1]]; ok {
				out["codec"] = p[1]
				setLabel(p[0])
			}
		}
	}
	return out
}
