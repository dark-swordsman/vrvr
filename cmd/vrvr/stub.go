package main

// VRChat's Tools\yt-dlp.exe: our stub while the app runs, VRChat's own otherwise.
//
// While the resolver is "ours", every 5 s: if yt-dlp.exe isn't our stub, save what is there
// (VRChat's own → data\backup\vrchat-yt-dlp.exe, also kept next to it as yt-dlp-original.exe
// for the stub's fallback; anything else → data\backup\other-stub.exe) and write ours. VRChat
// restores its own copy at start, so this also puts ours back after that. When another resolver
// program that replaces the file is running (otherResolvers), we leave it alone and raise an
// alert instead of fighting over it.
//
// On "VRChat's own" and when the app exits, VRChat's copy goes back from the backup.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	resolver "vrvr"
)

// Other programs known to put their own stub in VRChat's Tools folder and rewrite it while they
// run. The stub manager doesn't replace the file while one of them runs.
var otherResolvers = []string{"VRCVideoCacher"}

// otherResolverRunning returns the name of a running program from otherResolvers, or "".
func otherResolverRunning() string {
	for _, name := range otherResolvers {
		if programRunning(name) {
			return name
		}
	}
	return ""
}

func otherResolverNote(name string) string {
	return "another video resolver (" + name + ") is running and owns yt-dlp.exe"
}

const (
	stubMarker    = "vrvr-stub"         // in every version of our stub
	oldStubMarker = "vrc-resolver-stub" // the same, before the rename to vrvr (2026-12)
	bigExe        = 15_000_000          // VRChat's yt-dlp is ~36 MB; stubs are ~5-8 MB
)

type stubMgr struct {
	tools, backup, wantFile string
	ours                    string // SHA-256 of the embedded stub

	mu      sync.Mutex
	want    string // ours | vrchat
	note    string // last thing done or why not, for the page
	blocked string // why ours can't be installed right now ("" when fine)
}

func newStubMgr(vrchat, backup, state string) *stubMgr {
	h := sha256.Sum256(resolver.Stub)
	m := &stubMgr{backup: backup, wantFile: filepath.Join(state, "resolver"), ours: hex.EncodeToString(h[:]), want: "ours"}
	if vrchat != "" {
		m.tools = filepath.Join(vrchat, "Tools")
	}
	if b, err := os.ReadFile(m.wantFile); err == nil && strings.TrimSpace(string(b)) == "vrchat" {
		m.want = "vrchat"
	}
	return m
}

func (m *stubMgr) exePath() string { return filepath.Join(m.tools, "yt-dlp.exe") }

// classify says what a yt-dlp.exe is: ours | ours-old | vrchat | other | missing.
func (m *stubMgr) classify(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "missing"
	}
	h := sha256.Sum256(b)
	switch {
	case hex.EncodeToString(h[:]) == m.ours:
		return "ours"
	case bytes.Contains(b, []byte(stubMarker)), bytes.Contains(b, []byte(oldStubMarker)):
		return "ours-old"
	case len(b) > bigExe:
		return "vrchat"
	}
	return "other"
}

// Mode for the dashboard's Resolver switch.
func (m *stubMgr) Mode() string {
	if m.tools == "" {
		return "unset"
	}
	switch c := m.classify(m.exePath()); c {
	case "ours", "vrchat":
		return c
	case "ours-old":
		return "ours"
	case "other":
		return "other"
	default:
		return "unset"
	}
}

func (m *stubMgr) Want() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.want
}

func (m *stubMgr) Set(want string) (string, error) {
	if want != "ours" && want != "vrchat" {
		return "", fmt.Errorf("unknown resolver %q", want)
	}
	m.mu.Lock()
	m.want = want
	m.mu.Unlock()
	writeAtomic(m.wantFile, []byte(want+"\n"))
	if err := m.apply(); err != nil {
		return "", err
	}
	return m.Note(), nil
}

func (m *stubMgr) Note() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.note
}

// Blocked: why our stub can't go in right now ("" when it can).
func (m *stubMgr) Blocked() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.blocked
}

func (m *stubMgr) setNote(blocked, note string) {
	m.mu.Lock()
	changed := m.note != note
	m.note, m.blocked = note, blocked
	m.mu.Unlock()
	if changed && note != "" {
		log.Print("stub: " + note)
	}
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeAtomic(dst, b)
}

// apply makes Tools\yt-dlp.exe match the wanted resolver.
func (m *stubMgr) apply() error {
	if m.tools == "" || !exists(m.tools) {
		m.setNote("VRChat's Tools folder not found (start VRChat once)", "")
		return nil
	}
	os.MkdirAll(m.backup, 0o755)
	exe, orig := m.exePath(), filepath.Join(m.tools, "yt-dlp-original.exe")
	vrchatCopy := filepath.Join(m.backup, "vrchat-yt-dlp.exe")
	cur := m.classify(exe)
	if m.Want() == "vrchat" {
		if cur != "ours" && cur != "ours-old" {
			m.setNote("", "VRChat's own resolver is in place")
			return nil
		}
		if exists(vrchatCopy) {
			if err := copyFile(vrchatCopy, exe); err != nil {
				return fmt.Errorf("put VRChat's yt-dlp.exe back: %w", err)
			}
			m.setNote("", "put VRChat's own yt-dlp.exe back")
		} else {
			// No copy of VRChat's: remove ours; VRChat restores its own when it starts.
			os.Remove(exe)
			m.setNote("", "removed our stub; VRChat restores its own yt-dlp.exe at its next start")
		}
		os.Remove(orig)
		return nil
	}
	switch cur {
	case "ours":
		if !exists(orig) && exists(vrchatCopy) {
			copyFile(vrchatCopy, orig)
		}
		m.setNote("", "our stub is in place")
		return nil
	case "vrchat":
		if err := copyFile(exe, vrchatCopy); err != nil {
			return fmt.Errorf("save VRChat's yt-dlp.exe: %w", err)
		}
		copyFile(exe, orig)
	case "other":
		if name := otherResolverRunning(); name != "" {
			m.setNote(otherResolverNote(name)+"; close it to use this app", "")
			return nil
		}
		copyFile(exe, filepath.Join(m.backup, "other-stub.exe"))
	}
	if err := writeAtomic(exe, resolver.Stub); err != nil {
		// VRChat may be running yt-dlp.exe right now; the next check tries again.
		m.setNote("couldn't write yt-dlp.exe: "+err.Error(), "")
		return nil
	}
	if !exists(orig) && exists(vrchatCopy) {
		copyFile(vrchatCopy, orig)
	}
	what := map[string]string{"vrchat": "VRChat's", "other": "another program's", "ours-old": "an older version of ours", "missing": "no"}[cur]
	m.setNote("", fmt.Sprintf("installed our stub (replaced %s yt-dlp.exe)", what))
	return nil
}

// watch keeps the wanted state until stop closes, then restores VRChat's own.
func (m *stubMgr) watch(stop <-chan struct{}) {
	for {
		if err := m.apply(); err != nil {
			m.setNote(err.Error(), "")
		}
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// restore puts VRChat's own yt-dlp.exe back (app exit). The wanted mode stays as it was.
func (m *stubMgr) restore() {
	m.mu.Lock()
	want := m.want
	m.want = "vrchat"
	m.mu.Unlock()
	if err := m.apply(); err != nil {
		log.Print("restore: ", err)
	}
	m.mu.Lock()
	m.want = want
	m.mu.Unlock()
}
