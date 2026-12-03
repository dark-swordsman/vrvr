package main

// Report a problem: the page builds the scrubbed report (dash.Report) and shows it for review;
// these save it as a file and open a pre-filled GitHub issue in the browser. Both scrub the
// text again, in case something personal was typed or pasted into it.

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"vrvr/dash"
)

// maxIssueURL keeps the issue link under what GitHub and browsers accept (~8 KB).
const maxIssueURL = 7500

// downloadsDir: the desktop's Downloads folder, else the home folder.
func downloadsDir() string {
	home, _ := os.UserHomeDir()
	if out, err := exec.Command("xdg-user-dir", "DOWNLOAD").Output(); err == nil {
		if d := strings.TrimSpace(string(out)); d != "" && d != home && exists(d) {
			return d
		}
	}
	if d := filepath.Join(home, "Downloads"); exists(d) {
		return d
	}
	return home
}

func saveReport(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("the report is empty")
	}
	dir := downloadsDir()
	p := filepath.Join(dir, "vrvr-report-"+time.Now().Format("2006-01-02-1504")+".txt")
	if err := os.WriteFile(p, []byte(dash.Scrub(text, false)), 0o644); err != nil {
		return "", err
	}
	openFolder(dir)
	return "Saved " + p + " (its folder is opening)", nil
}

func issueURL(title, body string) string {
	body = dash.Scrub(body, false)
	if strings.TrimSpace(title) == "" {
		title = "Problem report"
	}
	title = dash.Scrub(title, false)
	link := func(b string) string {
		return "https://github.com/" + releaseRepo + "/issues/new?" + url.Values{"title": {title}, "body": {b}}.Encode()
	}
	u := link(body)
	for cut := len(body); len(u) > maxIssueURL && cut > 0; {
		cut = cut * 9 / 10
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		u = link(body[:cut] + "\n…(cut to fit the link; the attached report has everything)")
	}
	return u
}

func openIssue(title, body string) (string, error) {
	if err := openURL(issueURL(title, body)); err != nil {
		return "", err
	}
	return "Opened a new GitHub issue in your browser. Sign in, attach the saved report file, then Submit.", nil
}
