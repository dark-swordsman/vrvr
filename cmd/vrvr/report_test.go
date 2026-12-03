package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssueURL(t *testing.T) {
	u := issueURL("", strings.Repeat("ü&#\n", 3000))
	if len(u) > 8000 {
		t.Fatalf("issue link too long: %d", len(u))
	}
	p, err := url.Parse(u)
	if err != nil || p.Host != "github.com" || p.Path != "/"+releaseRepo+"/issues/new" {
		t.Fatalf("bad link %q: %v", u[:80], err)
	}
	q := p.Query()
	if q.Get("title") != "Problem report" || !strings.HasSuffix(q.Get("body"), "has everything)") {
		t.Fatalf("title %q, body end %q", q.Get("title"), q.Get("body")[len(q.Get("body"))-40:])
	}
}

func TestSaveReport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "") // no xdg-user-dir, no xdg-open: saves in home, opens nothing
	msg, err := saveReport("token visitorData: CgtabcDEF123xyz")
	if err != nil || !strings.Contains(msg, home+"/vrvr-report-") {
		t.Fatalf("%q %v", msg, err)
	}
	files, _ := filepath.Glob(filepath.Join(home, "vrvr-report-*.txt"))
	b, _ := os.ReadFile(files[0])
	if strings.Contains(string(b), "CgtabcDEF") {
		t.Fatalf("not scrubbed: %s", b)
	}
}
