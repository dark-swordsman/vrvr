package main

// App updates: notify only, never install. The app asks GitHub's API for the latest release of
// releaseRepo (the only host contacted for this), at most once a day: while the app is open
// (both platforms) and from vrvr-update.timer (Linux, which also shows a desktop notification
// once per new version). "Check for app updates" on the page checks at once. The result is
// kept in <state>/update-check.json; the page shows it with a button to the release page. The
// user downloads the new version and runs it (Linux: then Repair).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releaseRepo = "dark-swordsman/vrvr"

// updateRepo: VRVR_UPDATE_REPO=owner/name points the check at another repo (tests only).
func updateRepo() string {
	if r := os.Getenv("VRVR_UPDATE_REPO"); r != "" {
		return r
	}
	return releaseRepo
}

type updateState struct {
	Checked  time.Time `json:"checked"`
	Latest   string    `json:"latest"`             // tag of the latest release, "" when none is published
	URL      string    `json:"url"`                // its page
	Error    string    `json:"error,omitempty"`    // last check failed (Latest/URL are from before)
	Notified string    `json:"notified,omitempty"` // the version a desktop notification was shown for
}

var updateMu sync.Mutex

func updateFile(stateDir string) string { return filepath.Join(stateDir, "update-check.json") }

func loadUpdate(stateDir string) updateState {
	var s updateState
	if b, err := os.ReadFile(updateFile(stateDir)); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func saveUpdate(stateDir string, s updateState) {
	b, _ := json.MarshalIndent(s, "", "  ")
	os.MkdirAll(stateDir, 0o755)
	writeAtomic(updateFile(stateDir), append(b, '\n'))
}

// checkUpdate asks GitHub unless the last check is under a day old (force: always).
func checkUpdate(ctx context.Context, stateDir string, force bool) updateState {
	updateMu.Lock()
	defer updateMu.Unlock()
	s := loadUpdate(stateDir)
	if !force && time.Since(s.Checked) < 24*time.Hour {
		return s
	}
	latest, url, err := latestRelease(ctx)
	s.Checked = time.Now()
	if err != nil {
		s.Error = err.Error()
	} else {
		s.Latest, s.URL, s.Error = latest, url, ""
	}
	saveUpdate(stateDir, s)
	return s
}

// latestRelease: the newest published release. While this build is a pre-release (version
// has a "-alpha.N" or similar suffix) pre-releases count too, so alpha testers hear of the next
// alpha; GitHub's /releases/latest never returns a pre-release, hence the list.
func latestRelease(ctx context.Context) (tag, url string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+updateRepo()+"/releases?per_page=20", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "vrvr/"+version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", "", nil // no repo yet
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var list []struct {
		Tag        string `json:"tag_name"`
		URL        string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return "", "", err
	}
	pre := strings.Contains(version, "-")
	for _, r := range list {
		if r.Draft || (r.Prerelease && !pre) {
			continue
		}
		if tag != "" && !newer(r.Tag, tag) {
			continue
		}
		if !strings.HasPrefix(r.URL, "https://github.com/") {
			return "", "", fmt.Errorf("unexpected release link %q", r.URL)
		}
		tag, url = r.Tag, r.URL
	}
	return tag, url, nil
}

// newer: is release tag a (v1.2.3, v1.2.3-alpha.2) newer than version b? Semver order: the
// numbers first, then a version without a suffix is newer than one with ("1.0.0" > "1.0.0-alpha.3"),
// then the suffix's dot-separated parts (numbers as numbers). Non-numeric versions count as
// newer when they differ.
func newer(a, b string) bool {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	ma, sa, _ := strings.Cut(a, "-")
	mb, sb, _ := strings.Cut(b, "-")
	if c, ok := cmpParts(strings.Split(ma, "."), strings.Split(mb, "."), true); !ok {
		return a != b
	} else if c != 0 {
		return c > 0
	}
	switch {
	case sa == sb:
		return false
	case sa == "":
		return true
	case sb == "":
		return false
	}
	c, _ := cmpParts(strings.Split(sa, "."), strings.Split(sb, "."), false)
	return c > 0
}

// cmpParts compares dot-separated parts; numbers numerically, others as text (ok=false when
// numeric is required and a part isn't a number). A missing part counts as 0 (numeric) or older.
func cmpParts(pa, pb []string, numeric bool) (int, bool) {
	for i := 0; i < len(pa) || i < len(pb); i++ {
		if !numeric && (i >= len(pa) || i >= len(pb)) {
			if len(pa) > len(pb) {
				return 1, true
			}
			return -1, true
		}
		var x, y string
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		xi, err1 := strconv.Atoi(orZero(x))
		yi, err2 := strconv.Atoi(orZero(y))
		switch {
		case err1 == nil && err2 == nil:
			if xi != yi {
				return map[bool]int{true: 1, false: -1}[xi > yi], true
			}
		case numeric:
			return 0, false
		case x != y:
			return map[bool]int{true: 1, false: -1}[x > y], true
		}
	}
	return 0, true
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

// updateInfo is the "release" object in /api/status.
func updateInfo(stateDir string) map[string]any {
	s := loadUpdate(stateDir)
	out := map[string]any{"current": version, "latest": s.Latest, "url": s.URL, "error": s.Error,
		"available": s.Latest != "" && newer(s.Latest, version)}
	if !s.Checked.IsZero() {
		out["checked"] = s.Checked.Format("2006-01-02 15:04")
	}
	return out
}

// updateMessage says what a check found, for the page's status line and the command line.
func updateMessage(s updateState) string {
	switch {
	case s.Error != "":
		return "Couldn't check for app updates: " + s.Error
	case s.Latest == "":
		return "No release of VR Video Resolver is published yet (you have " + version + ")."
	case newer(s.Latest, version):
		return "VR Video Resolver " + s.Latest + " is available (you have " + version + "): " + s.URL
	}
	return "VR Video Resolver is up to date (" + version + ")."
}

// updateLoop: while the app is open, check at start and then whenever a day has passed.
func updateLoop(ctx context.Context, stateDir string) {
	for {
		checkUpdate(ctx, stateDir, false)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// notifyUpdate shows a desktop notification once per new version (Linux, from the daily timer).
func notifyUpdate(stateDir string, s updateState) {
	if s.Latest == "" || !newer(s.Latest, version) || s.Notified == s.Latest {
		return
	}
	if _, err := exec.LookPath("notify-send"); err != nil {
		return
	}
	err := exec.Command("notify-send", "--app-name=VR Video Resolver", "--icon=vrvr",
		"VR Video Resolver "+s.Latest+" is available",
		"You have "+version+". Download it from "+s.URL+", run it and press Repair.").Run()
	if err == nil {
		updateMu.Lock()
		s := loadUpdate(stateDir)
		s.Notified = s.Latest
		saveUpdate(stateDir, s)
		updateMu.Unlock()
	}
}
