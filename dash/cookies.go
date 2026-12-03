package dash

// YouTube cookies, opt-in: <state>/cookies holds "off" (the default when missing) or "firefox"
// (the default Firefox profile). vrvr-proxy reads it on every lookup and passes the profile to
// yt-dlp's --cookies-from-browser; the cookies stay on this machine and go only to YouTube.
// Any other value (a yt-dlp --cookies-from-browser spec written by hand) is shown as "custom".

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var cookiesFile string // set by Init

// cookieSetting is the setting as the proxy reads it ("auto"/"none" are older names).
func cookieSetting() string {
	v := readTrim(cookiesFile, "off")
	switch v {
	case "auto":
		return "firefox"
	case "none":
		return "off"
	}
	return v
}

var installDefault = regexp.MustCompile(`(?m)^\[Install[^\]]*\][^\[]*?^Default=(.+)$`)

// FirefoxProfile is the default Firefox profile's folder (profiles.ini's [Install...] section,
// as vrvr-proxy finds it), or "".
func FirefoxProfile() string {
	var bases []string
	if runtime.GOOS == "windows" {
		bases = []string{filepath.Join(os.Getenv("APPDATA"), "Mozilla", "Firefox")}
	} else {
		home, _ := os.UserHomeDir()
		bases = []string{filepath.Join(home, ".config/mozilla/firefox"), filepath.Join(home, ".mozilla/firefox")}
	}
	for _, base := range bases {
		b, err := os.ReadFile(filepath.Join(base, "profiles.ini"))
		if err != nil {
			continue
		}
		if m := installDefault.FindStringSubmatch(string(b)); m != nil {
			p := strings.TrimSpace(m[1])
			if !filepath.IsAbs(p) {
				p = filepath.Join(base, p)
			}
			return filepath.Clean(p)
		}
	}
	return ""
}
