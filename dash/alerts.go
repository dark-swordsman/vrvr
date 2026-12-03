// Alerts for the dashboard: known failure signatures and unexpected states, so the page says
// "something is broken" separately from the normal noise in the playback events.
//
// Levels:
//   - error: broken; videos won't play or won't play as set (tokens rejected, restream gave up,
//     lookup failed, a service down).
//   - warn: degraded but playing, or worth a look (stalls, failed segments, fallback to 360p,
//     CPU decoding, VRChat player errors).
//   - info: expected given a setting on this page, or an earlier error/warning that a later
//     success in the same log has cleared ("recovered").
//
// Log rules look at the last 15 minutes of the proxy's and the PO token server's logs. To add
// one, append to logRules: a match func, and optionally a recovery regexp seen after the last
// match. In hints, {proxy} and {pot} become Host.LogHint (how to read that log here).
package dash

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

// Alert is one entry of the page's Alerts section.
type Alert struct {
	Level  string `json:"level"`  // error | warn | info
	Title  string `json:"title"`  // what's wrong, plainly
	Detail string `json:"detail"` // newest matching log line, or the state found
	Hint   string `json:"hint"`   // where to look
	Last   string `json:"last"`   // HH:MM:SS of the newest match
	N      int    `json:"n"`      // matches in the window
}

const alertWindow = 15 * time.Minute

type logRule struct {
	src     string // proxy | pot
	level   string
	title   string
	hint    string
	match   func(string) bool
	recover *regexp.Regexp // a later line matching this clears the alert to info
	within  time.Duration  // only matches this recent count (0: alertWindow)
	min     int            // alert from this many matches (0: 1)
}

func re(s string) func(string) bool { return regexp.MustCompile(s).MatchString }

var (
	sabrNotOK = regexp.MustCompile(`sabr \d+p: (\S+)`)
	okAgain   = regexp.MustCompile(`: ready: |: fill from |served after|-> ok$`)
)

var logRules = []logRule{
	{"proxy", "error", "YouTube is rejecting our PO tokens",
		"The PO token server is handing out bad tokens. Check its 'homepage' lines: {pot}. See README.md, PO token helper.",
		re(`GVS PO Token|Error fetching PO Token`), okAgain, 0, 0},
	{"pot", "error", "PO token server can't fetch YouTube's homepage",
		"Its fallback tokens get rejected, so restreams stall. Check the full error: {pot}. scripts/vrvr-bgutil-patch.py covers the oversized-headers case.",
		re(`homepage-challenge: failed`), regexp.MustCompile(`Using challenge from the homepage`), 0, 0},
	{"pot", "warn", "YouTube's homepage no longer has the token challenge where bgutil looks",
		"bgutil's homepage patch needs updating; tokens may be rejected. {pot}",
		re(`homepage-challenge: (no ytcfg|no ytAtN|ytAtN payload missing)`), regexp.MustCompile(`Using challenge from the homepage`), 0, 0},
	{"proxy", "error", "Restream gave up on a video",
		"Out of worker restarts (3 in 10 min); the player gets 503 for this video until then. Look at the sabr lines before it: {proxy}",
		re(`^sabr [^/ ]+: (worker \w+, \d+ restarts in \d+ min already|formats changed after a worker restart)`), regexp.MustCompile(`: ready: `), 0, 0},
	{"proxy", "error", "Restream worker crashed or reported an error",
		"The worker lines: {proxy}",
		re(`worker error \(|worker exited \(`), okAgain, 0, 0},
	{"proxy", "error", "A video lookup failed (VRChat got no link)",
		"The resolve line lists every attempt and why it failed: {proxy}",
		re(`-> FAILED$`), regexp.MustCompile(`-> ok$`), 0, 0},
	{"proxy", "warn", "Restream stalled and restarted its worker",
		"Usually YouTube throttling or a token problem; it recovers by itself if fragments flow again.",
		re(`stalled: no fragment|starting worker again \(stalled\)`), regexp.MustCompile(`served after|: fill from `), 0, 0},
	{"proxy", "warn", "Player keeps getting failed segment requests (503)",
		"3 or more in the last 3 min. One right after a seek is normal; repeated, the stream isn't keeping up.",
		re(`: 503 (after|for seg)`), nil, 3 * time.Minute, 3},
	{"proxy", "warn", "Restream failed; fell back to YouTube's HLS",
		"The resolve line says why the restream failed: {proxy}",
		func(m string) bool {
			s := sabrNotOK.FindStringSubmatch(m)
			return strings.HasSuffix(m, "-> ok") && s != nil && s[1] != "ok"
		}, nil, 0, 0},
	{"proxy", "warn", "Fell back to 360p MP4",
		"Neither the restream nor HLS worked for this video. The resolve line: {proxy}",
		re(`progressive: mp4 link ok.*-> ok$`), nil, 0, 0},
	{"proxy", "warn", "YouTube is limiting the cookie account",
		"Lookups run without cookies until the cooldown in the line ends.",
		re(`account limited`), nil, 0, 0},
}

func hint(s string) string {
	return strings.NewReplacer("{proxy}", host.LogHint("proxy"), "{pot}", host.LogHint("pot")).Replace(s)
}

func logAlerts() []Alert {
	src := map[string][]Line{"proxy": host.Lines("proxy", alertWindow), "pot": host.Lines("pot", alertWindow)}
	var out []Alert
	for _, r := range logRules {
		var last *Line
		n := 0
		lines := src[r.src]
		within := r.within
		if within == 0 {
			within = alertWindow
		}
		for i := range lines {
			if time.Since(lines[i].T) < within && r.match(lines[i].Msg) {
				last, n = &lines[i], n+1
			}
		}
		if last == nil || n < max(r.min, 1) {
			continue
		}
		a := Alert{Level: r.level, Title: r.title, Detail: last.Msg, Hint: hint(r.hint), Last: last.T.Format("15:04:05"), N: n}
		if r.recover != nil {
			for _, l := range lines {
				if l.T.After(last.T) && r.recover.MatchString(l.Msg) {
					a.Level, a.Title = "info", r.title+" (recovered "+l.T.Format("15:04:05")+")"
					break
				}
			}
		}
		if len(a.Detail) > 300 {
			a.Detail = a.Detail[:300] + "…"
		}
		out = append(out, a)
	}
	return out
}

// NewAlert is a state alert stamped now.
func NewAlert(level, title, detail, hint string) Alert {
	return Alert{Level: level, Title: title, Detail: detail, Hint: hint, Last: time.Now().Format("15:04:05"), N: 1}
}

func stateAlerts() []Alert {
	out := host.StateAlerts()
	add := func(level, title, detail, hint string) { out = append(out, NewAlert(level, title, detail, hint)) }
	c := controls()
	switch c["resolver"] {
	case "ours":
	case "vrchat":
		add("info", "Using VRChat's own resolver", "YouTube at 360p, none of our fixes apply", "Switch with Resolver above.")
	default:
		add("info", "Resolver mode: "+c["resolver"], "not our resolver", "Switch with Resolver above.")
	}
	if c["resolver"] == "ours" {
		if c["quality"] == "mp4" {
			add("info", "Quality is set to 360p MP4", "set on this page", "")
		}
		if c["force"] != "off" && (c["quality"] == "hls" || c["quality"] == "mp4") {
			add("info", "Force resolution is ignored with quality "+c["quality"], "force "+c["force"], "")
		}
	}
	mu.Lock()
	var last sample
	if len(history) > 0 {
		last = history[len(history)-1]
	}
	mu.Unlock()
	if last.Mode == "cpu" {
		add("warn", "Video is decoding on the CPU, not NVDEC", "FFmpeg decoder threads running",
			"vrcnvdec isn't taking this stream; see the vrcnvdec log below and linux/proton/vrchat-nvdec/.")
	}
	var vErr []event
	for _, e := range vrchatEvents() {
		if benignVRC.MatchString(e.Msg) {
			continue
		}
		if t, err := time.ParseInLocation("15:04:05", e.T, time.Local); err == nil && e.Level == "error" {
			n := time.Now()
			t = time.Date(n.Year(), n.Month(), n.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
			if n.Sub(t) >= 0 && n.Sub(t) < alertWindow {
				vErr = append(vErr, e)
			}
		}
	}
	if len(vErr) > 0 {
		e := vErr[len(vErr)-1]
		out = append(out, Alert{Level: "warn", Title: "VRChat's video player reported errors", Detail: e.Msg,
			Hint: "Can be the world's player or a dead link, not our side; check Playback events below.", Last: e.T, N: len(vErr)})
	}
	return out
}

// benignVRC: errors VRChat logs for every empty video player in a world, nothing to do with playback.
var benignVRC = regexp.MustCompile(`No file path specified|No MediaReference specified|videoPlayer not assigned`)

var levelRank = map[string]int{"error": 0, "warn": 1, "info": 2}

func alerts() []Alert {
	a := append(append([]Alert{}, stateAlerts()...), logAlerts()...) // [] rather than null when empty
	sort.SliceStable(a, func(i, j int) bool {
		if levelRank[a[i].Level] != levelRank[a[j].Level] {
			return levelRank[a[i].Level] < levelRank[a[j].Level]
		}
		return a[i].Last > a[j].Last
	})
	return a
}
