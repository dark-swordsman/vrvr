// Package dash is the VRChat video dashboard: live playback stats, the quality and resolver
// switches, alerts and playback events, served as one page plus a JSON status endpoint.
//
// Where its data comes from depends on how the resolver runs, so the caller passes a Host:
// the desktop app's systemd backend on Linux (journald and systemctl) or its supervisor
// (cmd/vrvr, which supervises the proxy itself and keeps its logs in memory).
//
// Samples every second (page shows the last 2.5 min): GPU video decoder and GPU load (nvidia-smi),
// and on Linux VRChat's CPU use and whether it decodes on NVDEC or the CPU (sample_linux.go).
package dash

import (
	"bytes"
	"embed"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var page []byte

// The help pages (help/*.md): Markdown, shown by the page's Help view and linked from the
// README, so both read the same text. Platform-only parts sit between
// "<!-- only linux -->" (or windows) and "<!-- end -->"; the page drops the other platform's.
//
//go:embed help/*.md
var helpFS embed.FS

// Line is one log line of a supervised program, without the proxy's own repeated timestamp.
type Line struct {
	T   time.Time
	Msg string
}

// StripProxyTime drops the proxy's own "27/Nov/2026 03:58:03 " prefix.
func StripProxyTime(msg string) string {
	if f := strings.SplitN(msg, " ", 3); len(f) == 3 && strings.Count(f[0], "/") == 2 {
		return f[2]
	}
	return msg
}

// Host is what the dashboard needs from whatever runs the resolver.
type Host interface {
	// Lines returns the log of "proxy" (vrvr-proxy) or "pot" (the PO token server) since now-since.
	Lines(src string, since time.Duration) []Line
	// LogHint says how a person reads that log ("journalctl --user -u vrvr-proxy", a file path).
	LogHint(src string) string
	// ResolverMode is what VRChat's yt-dlp.exe currently is: ours | vrchat | other | unset | ...
	ResolverMode() string
	// SetResolver switches VRChat's yt-dlp.exe to "ours" or "vrchat" and says what it did.
	SetResolver(mode string) (string, error)
	// StateAlerts reports the host's own broken states (a program not running, updates failing).
	StateAlerts() []Alert
	// Settings adds rows to "Settings in effect".
	Settings() map[string]string
}

// Paths are the files and folders the dashboard reads or writes directly.
type Paths struct {
	State        string // folder with the proxy's quality and force-height files
	SabrDir      string // the proxy's SABR session folder
	VRChatLogDir string // folder with VRChat's output_log_*.txt ("" when not found)
	NvdecLog     string // Linux/Proton: vrcnvdec's status log ("" for none)
}

var (
	host  Host
	paths Paths
)

type sample struct {
	T       int64   `json:"t"`
	Dec     float64 `json:"dec"`  // GPU video decoder %
	GPU     float64 `json:"gpu"`  // GPU load %
	CPU     float64 `json:"cpu"`  // VRChat CPU, cores (Linux only)
	Mode    string  `json:"mode"` // nvdec | cpu | idle | off | n/a
	Threads int     `json:"cpuDecThreads"`
}

type session struct {
	Name     string  `json:"name"`
	Segments int     `json:"segments"`
	MB       float64 `json:"mb"`
	Last     string  `json:"last"`
}

var (
	mu      sync.Mutex
	history []sample
)

func gpu() (dec, load float64) {
	cmd := exec.Command("nvidia-smi", "--query-gpu=utilization.decoder,utilization.gpu", "--format=csv,noheader,nounits")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return -1, -1
	}
	f := strings.Split(strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]), ",")
	if len(f) == 2 {
		dec, _ = strconv.ParseFloat(strings.TrimSpace(f[0]), 64)
		load, _ = strconv.ParseFloat(strings.TrimSpace(f[1]), 64)
	}
	return
}

func sampleLoop(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		s := sample{T: time.Now().Unix(), Mode: "off"}
		s.Dec, s.GPU = gpu()
		sampleVRChat(&s)
		mu.Lock()
		history = append(history, s)
		if len(history) > 300 {
			history = history[len(history)-300:]
		}
		mu.Unlock()
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
		}
	}
}

func settings() map[string]string {
	out := vrchatEnv()
	for k, v := range host.Settings() {
		out[k] = v
	}
	return out
}

func sessions() []session {
	var list []session
	dirs, _ := filepath.Glob(filepath.Join(paths.SabrDir, "*"))
	for _, d := range dirs {
		s := session{Name: filepath.Base(d)}
		var last time.Time
		segs, _ := filepath.Glob(filepath.Join(d, "seg_*.m4s"))
		s.Segments = len(segs)
		filepath.Walk(d, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				s.MB += float64(fi.Size()) / 1e6
				if fi.ModTime().After(last) {
					last = fi.ModTime()
				}
			}
			return nil
		})
		if !last.IsZero() {
			s.Last = last.Format("15:04:05")
		}
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Last > list[j].Last })
	return list
}

func tail(lines []string, n int) []string {
	if len(lines) > n {
		return lines[len(lines)-n:]
	}
	return lines
}

func events() (proxy, nvdec []string) {
	for _, l := range host.Lines("proxy", 48*time.Hour) {
		if strings.Contains(l.Msg, "resolve (") || strings.HasPrefix(l.Msg, "sabr ") {
			proxy = append(proxy, l.T.Format("15:04:05")+" "+l.Msg)
		}
	}
	if paths.NvdecLog != "" {
		b, _ := os.ReadFile(paths.NvdecLog)
		if t := strings.TrimSpace(string(b)); t != "" {
			nvdec = strings.Split(t, "\n")
		}
	}
	return tail(proxy, 20), tail(nvdec, 8)
}

// Handler serves the page, /api/status and /api/control, plus extra routes (the app's own)
// on the same mux.
func Handler(extra map[string]http.HandlerFunc) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Classes the page would otherwise learn from the first /api/status, so the layout is
		// right from the first frame: the app's card, and the Linux-only cards.
		cls := "loading"
		if AppInfo != nil {
			cls += " hasapp"
		}
		if runtime.GOOS != "linux" {
			cls += " nolinux"
		}
		w.Write(bytes.Replace(page, []byte("<body>"), []byte(`<body class="`+cls+`">`), 1))
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := append([]sample(nil), history...)
		mu.Unlock()
		proxy, nvdec := events()
		np := nowPlaying()
		var meta *videoMeta
		if np != nil {
			meta = metaFor(np["video"])
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"history": h, "settings": settings(), "sessions": sessions(), "proxy": proxy, "nvdec": nvdec,
			"controls": controls(), "events": playbackEvents(), "now": np, "meta": meta, "alerts": alerts(),
			"platform": runtime.GOOS, "app": appInfo(), "proton": protonChecks(),
		})
	})
	mux.HandleFunc("/api/control", handleControl)
	mux.HandleFunc("/api/report", handleReport)
	mux.HandleFunc("/api/thumb", handleThumb)
	mux.HandleFunc("/help/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/help/")
		b, err := helpFS.ReadFile("help/" + name)
		if err != nil || strings.Contains(name, "/") || !strings.HasSuffix(name, ".md") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Write(b)
	})
	for path, f := range extra {
		mux.HandleFunc(path, f)
	}
	return mux
}

// AppInfo, when set, adds an "app" object to the status (the desktop app's own state).
var AppInfo func() any

func appInfo() any {
	if AppInfo == nil {
		return nil
	}
	return AppInfo()
}

// Init sets where the data comes from; call it before Handler or Serve.
func Init(h Host, p Paths) {
	host, paths = h, p
	qualityFile = filepath.Join(p.State, "quality")
	forceFile = filepath.Join(p.State, "force-height")
	cookiesFile = filepath.Join(p.State, "cookies")
}

// StartSampling samples until stop is closed.
func StartSampling(stop <-chan struct{}) {
	mu.Lock()
	history = nil
	mu.Unlock()
	go sampleLoop(stop)
}
