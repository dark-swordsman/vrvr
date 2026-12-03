package main

// Dependencies, downloaded into <base>/data/deps at first start and kept current:
//
//	python/         Windows: the official embeddable Python, pinned by version and SHA-256
//	                (Linux uses python3 from PATH)
//	yt-dlp.pyz      yt-dlp nightly as its Python zipapp (run by the proxy's Python: no PyInstaller
//	                binary, which antivirus tools flag and Wine can't run), checked against the
//	                release's SHA2-256SUMS; daily update
//	sabr-py/yt-dlp.zip  bashonly's yt-dlp SABR build (a Python zipapp the SABR worker imports);
//	                daily update
//	deno[.exe]      JS runtime for yt-dlp's YouTube challenges and the PO token server
//	ffmpeg/         Windows: BtbN's LGPL shared build (ffmpeg.exe and its DLLs); Linux: PATH
//	bgutil/server/  the PO token server, built from the latest bgutil-ytdlp-pot-provider
//	                release's source with deno (no Node.js), patched by vrvr-bgutil-patch.py;
//	                its yt-dlp plugin goes to bgutil/server/yt-dlp-plugins/
//	deno-cache/     deno's npm cache for bgutil (DENO_DIR)
//	versions.json   what is installed, and when updates were last checked
//
// Every download goes to a temporary name and replaces the old copy only when complete and
// verified, so a failed update leaves the working version in place.

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	pythonVersion = "3.14.10"
	pythonSHA256  = "90905e64a840557d8c1bc4f5b74db3d7ee85e3ffb217611cac1c7813acea4159" // python.org's SPDX file agrees
	ytdlpBase     = "https://github.com/yt-dlp/yt-dlp-nightly-builds/releases/latest/download/"
	sabrBase      = "https://github.com/bashonly/yt-dlp/releases/download/sabr/" // rolling release of the sabr branch
	denoBase      = "https://github.com/denoland/deno/releases/latest/download/"
	ffmpegBase    = "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
	ffmpegZip     = "ffmpeg-master-latest-win64-lgpl-shared.zip"
	bgutilRepo    = "Brainicism/bgutil-ytdlp-pot-provider"
	updateEvery   = 24 * time.Hour
)

type versions struct {
	Python      string    `json:"python,omitempty"`
	YtDlp       string    `json:"yt-dlp,omitempty"` // SHA-256 of the binary (nightlies don't say their version cheaply)
	YtDlpName   string    `json:"yt-dlp-version,omitempty"`
	Sabr        string    `json:"sabr,omitempty"` // SHA-256 of the zipapp
	SabrName    string    `json:"sabr-version,omitempty"`
	Deno        string    `json:"deno,omitempty"`
	Ffmpeg      string    `json:"ffmpeg,omitempty"`
	Bgutil      string    `json:"bgutil,omitempty"` // release tag
	LastCheck   time.Time `json:"last-check"`
	LastError   string    `json:"last-error,omitempty"`
	LastErrorAt time.Time `json:"last-error-at,omitempty"`
}

type deps struct {
	dir      string
	progress func(string) // phase text for the page
	// swapBgutil runs do (which replaces the bgutil folder) with the token server stopped:
	// Windows can't rename a folder a running program has open.
	swapBgutil func(do func() error) error
	mu         sync.Mutex
	v          versions
}

func newDeps(dir string, progress func(string)) *deps {
	d := &deps{dir: dir, progress: progress, swapBgutil: func(do func() error) error { return do() }}
	b, _ := os.ReadFile(filepath.Join(dir, "versions.json"))
	json.Unmarshal(b, &d.v)
	return d
}

func (d *deps) save() {
	d.mu.Lock()
	b, _ := json.MarshalIndent(d.v, "", "  ")
	d.mu.Unlock()
	writeAtomic(filepath.Join(d.dir, "versions.json"), b)
}

func (d *deps) path(name string) string { return filepath.Join(d.dir, name) }

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Python returns the interpreter the proxy runs on.
func (d *deps) Python() string {
	if runtime.GOOS == "windows" {
		return d.path(`python\python.exe`)
	}
	if p, err := exec.LookPath("python3"); err == nil {
		return p
	}
	return "python3"
}

func (d *deps) YtDlp() string { return d.path("yt-dlp.pyz") }
func (d *deps) Deno() string  { return d.path(exe("deno")) }
func (d *deps) Ffmpeg() string {
	if runtime.GOOS == "windows" {
		return d.path(`ffmpeg\ffmpeg.exe`)
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return "ffmpeg"
}
func (d *deps) BgutilServer() string { return d.path(filepath.Join("bgutil", "server")) }
func (d *deps) DenoCache() string    { return d.path("deno-cache") }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Versions for the page.
func (d *deps) Versions() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	short := func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	}
	out := map[string]string{
		"yt-dlp":            first(d.v.YtDlpName, short(d.v.YtDlp)),
		"yt-dlp SABR build": first(d.v.SabrName, short(d.v.Sabr)),
		"deno":              d.v.Deno,
		"bgutil":            d.v.Bgutil,
		"ffmpeg":            d.v.Ffmpeg,
		"python":            d.v.Python,
	}
	if !d.v.LastCheck.IsZero() {
		out["updates checked"] = d.v.LastCheck.Local().Format("2006-01-02 15:04")
	}
	return out
}

func first(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

type depStep struct {
	name string
	have func() bool
	get  func(context.Context) error
}

func (d *deps) steps() []depStep {
	return []depStep{
		{"Python", func() bool { return runtime.GOOS != "windows" || exists(d.Python()) }, d.installPython},
		{"yt-dlp", func() bool { return exists(d.YtDlp()) }, func(c context.Context) error { _, err := d.updateYtDlp(c); return err }},
		{"yt-dlp SABR build", func() bool { return exists(d.path("sabr-py/yt-dlp.zip")) }, func(c context.Context) error { _, err := d.updateSabr(c); return err }},
		{"deno", func() bool { return exists(d.Deno()) }, d.installDeno},
		{"ffmpeg", func() bool { return runtime.GOOS != "windows" || exists(d.Ffmpeg()) }, d.installFfmpeg},
		{"CA certificates", func() bool { return runtime.GOOS != "windows" || exists(d.CACerts()) }, func(c context.Context) error { _, err := d.updateCACerts(c, true); return err }},
		{"PO token server", d.bgutilOK, func(c context.Context) error { _, err := d.updateBgutil(c); return err }},
		{"PO token server patch", d.bgutilPatched, d.repatchBgutil},
	}
}

// Missing names the components Install would fetch.
func (d *deps) Missing() []string {
	var out []string
	for _, s := range d.steps() {
		if !s.have() {
			out = append(out, s.name)
		}
	}
	return out
}

// Install fetches whatever is missing. Safe to call on every start.
func (d *deps) Install(ctx context.Context) error {
	os.MkdirAll(d.dir, 0o755)
	for _, s := range d.steps() {
		if s.have() {
			continue
		}
		d.progress("Installing " + s.name + "…")
		if err := s.get(ctx); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
		d.save()
	}
	if runtime.GOOS != "windows" {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return fmt.Errorf("ffmpeg not found on PATH (install it with your package manager)")
		}
	}
	return nil
}

// UpdateDue: more than a day since the last check.
func (d *deps) UpdateDue() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Since(d.v.LastCheck) > updateEvery
}

// Update checks yt-dlp, the SABR build and bgutil. It returns which of them changed, so the
// caller restarts what uses them ("bgutil" → token server; the others are read per lookup or
// per restream session).
func (d *deps) Update(ctx context.Context) (changed []string, err error) {
	for _, u := range []struct {
		name string
		f    func(context.Context) (bool, error)
	}{{"yt-dlp", d.updateYtDlp}, {"sabr", d.updateSabr}, {"bgutil", d.updateBgutil},
		{"CA certificates", func(c context.Context) (bool, error) { return d.updateCACerts(c, false) }}} {
		c, e := u.f(ctx)
		if e != nil {
			err = fmt.Errorf("%s: %w", u.name, e)
			break
		}
		if c {
			changed = append(changed, u.name)
		}
	}
	d.mu.Lock()
	d.v.LastCheck = time.Now()
	if err != nil {
		d.v.LastError, d.v.LastErrorAt = err.Error(), time.Now()
	} else {
		d.v.LastError = ""
	}
	d.mu.Unlock()
	d.save()
	return changed, err
}

// LastError of the most recent update check ("" when it worked).
func (d *deps) LastError() (string, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.v.LastError, d.v.LastErrorAt
}

// region: downloads

var client = &http.Client{Timeout: 15 * time.Minute}

// download fetches url to dst (a temporary name next to the target), reporting progress.
func (d *deps) download(ctx context.Context, url, dst, label string) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("User-Agent", "vrvr")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total, done, last := resp.ContentLength, int64(0), time.Time{}
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if time.Since(last) > 500*time.Millisecond {
				last = time.Now()
				if total > 0 {
					d.progress(fmt.Sprintf("Downloading %s: %d of %d MB", label, done>>20, total>>20))
				} else {
					d.progress(fmt.Sprintf("Downloading %s: %d MB", label, done>>20))
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return f.Close()
}

func getText(ctx context.Context, url string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("User-Agent", "vrvr")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

func fileSHA256(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))
}

// sumFor finds name's hash in a "<sha256>  <name>" list (yt-dlp's SHA2-256SUMS, BtbN's checksums).
func sumFor(list, name string) string {
	for _, l := range strings.Split(list, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

func verify(p, want string) error {
	if want == "" {
		return fmt.Errorf("no published checksum for %s", filepath.Base(p))
	}
	if got := fileSHA256(p); got != want {
		return fmt.Errorf("checksum mismatch for %s", filepath.Base(p))
	}
	return nil
}

// replace moves src over dst, keeping the old dst as dst.prev when keepPrev.
func replace(src, dst string, keepPrev bool) error {
	if keepPrev && exists(dst) {
		os.Remove(dst + ".prev")
		if err := os.Rename(dst, dst+".prev"); err != nil {
			return err
		}
	}
	return os.Rename(src, dst)
}

func writeAtomic(p string, b []byte) error {
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// endregion

func (d *deps) installPython(ctx context.Context) error {
	name := "python-" + pythonVersion + "-embed-amd64.zip"
	tmp := d.path(name + ".part")
	defer os.Remove(tmp)
	if err := d.download(ctx, "https://www.python.org/ftp/python/"+pythonVersion+"/"+name, tmp, "Python"); err != nil {
		return err
	}
	if err := verify(tmp, pythonSHA256); err != nil {
		return err
	}
	dir := d.path("python")
	os.RemoveAll(dir + ".new")
	if err := unzip(tmp, dir+".new", nil); err != nil {
		return err
	}
	os.RemoveAll(dir)
	if err := os.Rename(dir+".new", dir); err != nil {
		return err
	}
	d.v.Python = pythonVersion
	return nil
}

// updateYtDlp installs or updates yt-dlp nightly when the published checksum differs.
func (d *deps) updateYtDlp(ctx context.Context) (bool, error) {
	const asset = "yt-dlp" // the zipapp
	sums, err := getText(ctx, ytdlpBase+"SHA2-256SUMS")
	if err != nil {
		return false, err
	}
	want := sumFor(sums, asset)
	if want != "" && want == fileSHA256(d.YtDlp()) {
		return false, nil
	}
	tmp := d.YtDlp() + ".part"
	defer os.Remove(tmp)
	if err := d.download(ctx, ytdlpBase+asset, tmp, "yt-dlp"); err != nil {
		return false, err
	}
	if err := verify(tmp, want); err != nil {
		return false, err
	}
	os.Chmod(tmp, 0o755)
	if err := replace(tmp, d.YtDlp(), true); err != nil {
		return false, err
	}
	d.mu.Lock()
	d.v.YtDlp = want
	d.mu.Unlock()
	if out, err := hidden(exec.Command(d.Python(), "-I", d.YtDlp(), "--version")).Output(); err == nil {
		d.mu.Lock()
		d.v.YtDlpName = strings.TrimSpace(string(out))
		d.mu.Unlock()
	}
	return true, nil
}

func (d *deps) updateSabr(ctx context.Context) (bool, error) {
	sums, err := getText(ctx, sabrBase+"SHA2-256SUMS")
	if err != nil {
		return false, err
	}
	want, dst := sumFor(sums, "yt-dlp"), d.path("sabr-py/yt-dlp.zip")
	if want != "" && want == fileSHA256(dst) {
		return false, nil
	}
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".part"
	defer os.Remove(tmp)
	if err := d.download(ctx, sabrBase+"yt-dlp", tmp, "yt-dlp SABR build"); err != nil {
		return false, err
	}
	if err := verify(tmp, want); err != nil {
		return false, err
	}
	if err := replace(tmp, dst, true); err != nil {
		return false, err
	}
	d.mu.Lock()
	d.v.Sabr = want
	d.mu.Unlock()
	if py := d.Python(); exists(py) || runtime.GOOS != "windows" {
		out, err := hidden(exec.Command(py, "-I", "-c",
			"import sys; sys.path.insert(0, sys.argv[1]); import yt_dlp.version as v; print(v.__version__)", dst)).Output()
		if err == nil {
			d.mu.Lock()
			d.v.SabrName = strings.TrimSpace(string(out))
			d.mu.Unlock()
		}
	}
	return true, nil
}

func (d *deps) installDeno(ctx context.Context) error {
	asset := "deno-x86_64-unknown-linux-gnu.zip"
	if runtime.GOOS == "windows" {
		asset = "deno-x86_64-pc-windows-msvc.zip"
	}
	sumText, err := getText(ctx, denoBase+asset+".sha256sum")
	if err != nil {
		return err
	}
	want := ""
	for _, f := range strings.Fields(strings.ToLower(sumText)) {
		if len(f) == 64 && strings.Trim(f, "0123456789abcdef") == "" {
			want = f
			break
		}
	}
	tmp := d.path(asset + ".part")
	defer os.Remove(tmp)
	if err := d.download(ctx, denoBase+asset, tmp, "deno"); err != nil {
		return err
	}
	if err := verify(tmp, want); err != nil {
		return err
	}
	out := d.path("deno.new")
	os.RemoveAll(out)
	defer os.RemoveAll(out)
	if err := unzip(tmp, out, func(n string) bool { return n == exe("deno") }); err != nil {
		return err
	}
	os.Chmod(filepath.Join(out, exe("deno")), 0o755)
	if err := replace(filepath.Join(out, exe("deno")), d.Deno(), false); err != nil {
		return err
	}
	if v, err := hidden(exec.Command(d.Deno(), "--version")).Output(); err == nil {
		d.v.Deno = strings.Fields(string(v) + " ? ?")[1]
	}
	return nil
}

// CA certificates (Windows): Mozilla's root certificates as curl.se publishes them, for the
// proxy's Python (SSL_CERT_FILE). Python reads Windows' certificate store but can't make Windows
// fetch a root it doesn't have yet, and a fresh Windows has few: Google's GTS roots arrive only
// when a browser first needs them, so every YouTube lookup failed with CERTIFICATE_VERIFY_FAILED
// on a fresh install (found in the Windows 10 test VM). Go and deno bring their own handling.
const caURL = "https://curl.se/ca/cacert.pem"

func (d *deps) CACerts() string { return d.path("cacert.pem") }

// updateCACerts downloads the bundle when missing (force) or older than 30 days.
func (d *deps) updateCACerts(ctx context.Context, force bool) (bool, error) {
	if runtime.GOOS != "windows" {
		return false, nil
	}
	if fi, err := os.Stat(d.CACerts()); err == nil && !force && time.Since(fi.ModTime()) < 30*24*time.Hour {
		return false, nil
	}
	sums, err := getText(ctx, caURL+".sha256")
	if err != nil {
		return false, err
	}
	tmp := d.CACerts() + ".part"
	defer os.Remove(tmp)
	if err := d.download(ctx, caURL, tmp, "CA certificates"); err != nil {
		return false, err
	}
	if err := verify(tmp, sumFor(sums, "cacert.pem")); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, d.CACerts())
}

func (d *deps) installFfmpeg(ctx context.Context) error {
	sums, err := getText(ctx, ffmpegBase+"checksums.sha256")
	if err != nil {
		return err
	}
	tmp := d.path(ffmpegZip + ".part")
	defer os.Remove(tmp)
	if err := d.download(ctx, ffmpegBase+ffmpegZip, tmp, "ffmpeg"); err != nil {
		return err
	}
	if err := verify(tmp, sumFor(sums, ffmpegZip)); err != nil {
		return err
	}
	dir := d.path("ffmpeg")
	os.RemoveAll(dir + ".new")
	// Only bin/ffmpeg.exe and the DLLs it loads; flattened.
	err = unzipFlat(tmp, dir+".new", func(n string) bool {
		base := filepath.Base(n)
		return strings.Contains(n, "/bin/") && (base == "ffmpeg.exe" || strings.HasSuffix(base, ".dll"))
	})
	if err != nil {
		return err
	}
	os.RemoveAll(dir)
	if err := os.Rename(dir+".new", dir); err != nil {
		return err
	}
	d.v.Ffmpeg = "BtbN " + time.Now().Format("2006-01-02")
	return nil
}

// updateBgutil builds the newest bgutil release from source when the tag changed.
func (d *deps) updateBgutil(ctx context.Context) (bool, error) {
	text, err := getText(ctx, "https://api.github.com/repos/"+bgutilRepo+"/releases/latest")
	if err != nil {
		return false, err
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal([]byte(text), &rel); err != nil || rel.Tag == "" {
		return false, fmt.Errorf("bgutil release: %v", err)
	}
	d.mu.Lock()
	cur := d.v.Bgutil
	d.mu.Unlock()
	if rel.Tag == cur && d.bgutilOK() {
		return false, nil
	}
	if !exists(d.Deno()) {
		return false, fmt.Errorf("deno is missing")
	}
	tgz := d.path("bgutil-" + rel.Tag + ".tar.gz.part")
	defer os.Remove(tgz)
	if err := d.download(ctx, "https://github.com/"+bgutilRepo+"/archive/refs/tags/"+rel.Tag+".tar.gz", tgz, "PO token server source"); err != nil {
		return false, err
	}
	stage := d.path("bgutil.new")
	os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	// <repo>-<tag>/server/** → server/**; <repo>-<tag>/plugin/** → server/yt-dlp-plugins/bgutil-ytdlp-pot-provider/**
	err = untargz(tgz, stage, func(n string) string {
		parts := strings.SplitN(n, "/", 3)
		if len(parts) < 3 {
			return ""
		}
		switch parts[1] {
		case "server":
			return filepath.Join("server", parts[2])
		case "plugin":
			return filepath.Join("server", "yt-dlp-plugins", "bgutil-ytdlp-pot-provider", parts[2])
		}
		return ""
	})
	if err != nil {
		return false, err
	}
	if err := patchBgutil(d.Python(), filepath.Join(stage, "server", "src", "session_manager.ts")); err != nil {
		return false, err
	}
	// deno install runs only in the final folder, with the token server stopped: on Windows
	// deno links node_modules with junctions, which hold absolute paths, so installing in
	// bgutil.new and renaming it afterwards leaves every link pointing at the deleted folder
	// ("Could not resolve express", "Cannot find module …bgutil.new…"). A failed install puts
	// the previous folder back.
	dst := d.path("bgutil")
	err = d.swapBgutil(func() error {
		os.RemoveAll(dst + ".old")
		if exists(dst) {
			if err := os.Rename(dst, dst+".old"); err != nil {
				return fmt.Errorf("replace bgutil: %w", err)
			}
		}
		if err := os.Rename(stage, dst); err != nil {
			os.Rename(dst+".old", dst)
			return err
		}
		d.progress("Installing the PO token server's packages (deno install)…")
		if err := d.denoInstall(ctx, filepath.Join(dst, "server")); err != nil {
			os.RemoveAll(dst)
			os.Rename(dst+".old", dst)
			return err
		}
		os.RemoveAll(dst + ".old")
		return nil
	})
	if err != nil {
		return false, err
	}
	d.mu.Lock()
	d.v.Bgutil = rel.Tag
	d.mu.Unlock()
	return true, nil
}

// bgutilOK: the token server's packages resolve (a broken junction on Windows fails this too).
func (d *deps) bgutilOK() bool {
	return exists(filepath.Join(d.BgutilServer(), "node_modules", "express", "package.json"))
}

// bgutilPatched: our current patches are in the token server's source (an install from an older
// app has only the first; vrvr-bgutil-patch.py adds the rest, idempotently).
func (d *deps) bgutilPatched() bool {
	b, err := os.ReadFile(filepath.Join(d.BgutilServer(), "src", "session_manager.ts"))
	return err != nil || strings.Contains(string(b), "PATCH(vrvr throttle") // no source: the step above installs it
}

func (d *deps) repatchBgutil(ctx context.Context) error {
	return d.swapBgutil(func() error {
		return patchBgutil(d.Python(), filepath.Join(d.BgutilServer(), "src", "session_manager.ts"))
	})
}

func (d *deps) denoInstall(ctx context.Context, dir string) error {
	cmd := hidden(exec.CommandContext(ctx, d.Deno(), "install", "--node-modules-dir=auto", "--allow-scripts=npm:canvas"))
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "DENO_DIR="+d.DenoCache(), "NO_COLOR=1", "DENO_NO_UPDATE_CHECK=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("deno install: %v: %s", err, lastLines(string(out), 3))
	}
	return nil
}

// patchBgutil runs scripts/vrvr-bgutil-patch.py (embedded, written to the app folder at start).
func patchBgutil(python, file string) error {
	out, err := hidden(exec.Command(python, "-I", filepath.Join(appDir, "vrvr-bgutil-patch.py"), file)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("bgutil patch: %v: %s", err, lastLines(string(out), 3))
	}
	return nil
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, " | ")
}

// region: archives

func safeJoin(dir, name string) (string, error) {
	p := filepath.Join(dir, filepath.FromSlash(name))
	if !strings.HasPrefix(p, filepath.Clean(dir)+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path in archive: %s", name)
	}
	return p, nil
}

// unzip extracts (only names keep accepts, when given) keeping the layout.
func unzip(src, dir string, keep func(string) bool) error {
	return unzipWith(src, dir, func(n string) string {
		if keep != nil && !keep(n) {
			return ""
		}
		return n
	})
}

// unzipFlat extracts accepted files directly into dir.
func unzipFlat(src, dir string, keep func(string) bool) error {
	return unzipWith(src, dir, func(n string) string {
		if !keep(n) {
			return ""
		}
		return filepath.Base(n)
	})
}

func unzipWith(src, dir string, name func(string) string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		n := name(f.Name)
		if n == "" {
			continue
		}
		p, err := safeJoin(dir, n)
		if err != nil {
			return err
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func untargz(src, dir string, name func(string) string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		n := name(h.Name)
		if n == "" {
			continue
		}
		p, err := safeJoin(dir, n)
		if err != nil {
			return err
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(h.Mode)&0o755|0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, tr)
		out.Close()
		if err != nil {
			return err
		}
	}
}

// endregion
