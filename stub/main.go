// yt-dlp.exe stand-in for VRChat (Windows, or Linux under Proton). It sends the URL VRChat
// wants resolved to vrvr-proxy's resolver and prints the media URL. It passes the full -f
// string so the resolver can use VRChat's height cap.
//
// Build: GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o yt-dlp.exe
// Installed by the desktop app (its stub manager). Background: README.md.
package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	version = "vrvr-stub 4"
)

// vrvr-proxy's resolver.
const endpoint = "http://127.0.0.1:9698/api/getvideo"

// Options VRChat (or yt-dlp in general) passes with a separate value.
var valueOpts = map[string]bool{
	"-f": true, "--format": true, "--exp-allow": true, "--wild-allow": true,
	"-o": true, "--output": true, "--cookies": true, "--user-agent": true, "--referer": true,
	"--add-header": true, "--extractor-args": true, "-S": true, "--format-sort": true,
}

var logFile *os.File

func logf(format string, a ...any) {
	if logFile != nil {
		fmt.Fprintf(logFile, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
	}
}

func fail(msg string) {
	logf("[Error] %s", msg)
	fmt.Fprintln(os.Stderr, "ERROR: "+msg)
	os.Exit(1)
}

func main() {
	args := os.Args[1:]
	if exe, err := os.Executable(); err == nil {
		logFile, _ = os.OpenFile(filepath.Join(filepath.Dir(exe), "ytdl.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	}
	for _, a := range args {
		if a == "--version" {
			fmt.Println(version)
			return
		}
		if a == "-U" || a == "--update" {
			fmt.Println("yt-dlp is managed by vrvr-proxy; nothing to update")
			return
		}
	}

	var target, format string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if valueOpts[a] && i+1 < len(args) {
			if a == "-f" || a == "--format" {
				format = args[i+1]
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "--format=") {
			format = strings.TrimPrefix(a, "--format=")
			continue
		}
		if !strings.HasPrefix(a, "-") && target == "" {
			target = a
		}
	}
	avpro := !strings.Contains(format, "[protocol^=http]")
	logf("Starting with args: %s, avPro: %s, source: vrchat, stub: %s", strings.Join(args, " "), map[bool]string{true: "True", false: "False"}[avpro], version)
	if target == "" {
		fail("no URL in arguments")
	}

	q := url.Values{}
	q.Set("url", target)
	q.Set("avpro", fmt.Sprint(avpro))
	q.Set("source", "vrchat")
	q.Set("format", format)
	client := &http.Client{Timeout: 100 * time.Second}
	ep := endpoint
	if e := os.Getenv("VRVR_ENDPOINT"); e != "" { // for tests only
		ep = e
	}
	resp, err := client.Get(ep + "?" + q.Encode())
	if err != nil {
		fallback(args, err.Error())
		fail("resolver unreachable: " + err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	text := strings.TrimSpace(string(body))
	if resp.StatusCode != http.StatusOK || text == "" {
		fail(fmt.Sprintf("resolver answered %d: %s", resp.StatusCode, text))
	}
	logf("[Response] %s", text)
	fmt.Println(text)
}

// fallback: when nothing answers (the desktop app isn't running, or crashed and left this stub
// in place), run VRChat's own yt-dlp, which the app keeps next to us as yt-dlp-original.exe.
// Returns only when there is none.
func fallback(args []string, why string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	orig := filepath.Join(filepath.Dir(exe), "yt-dlp-original.exe")
	if _, err := os.Stat(orig); err != nil {
		return
	}
	logf("[Fallback] resolver unreachable (%s); running %s", why, orig)
	cmd := exec.Command(orig, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		os.Exit(ee.ExitCode())
	}
	if err != nil {
		logf("[Fallback] %v", err)
		return
	}
	os.Exit(0)
}
