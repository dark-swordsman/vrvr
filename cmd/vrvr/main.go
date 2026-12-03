// vrvr: the desktop app, the front end and control panel for the resolver.
// What runs the resolver's programs is a backend (backend.go):
//
//   - Windows, and Linux with -standalone: the app itself (backend_supervisor.go). It downloads
//     the dependencies, puts our stub in VRChat's Tools folder and runs the proxy and the token
//     server while it is open. Everything lives in one folder: %LOCALAPPDATA%\vrvr
//     on Windows, ~/.local/share/vrvr-standalone on Linux (VRVR_HOME or -base to
//     change it). Removing the app = closing it and deleting that folder.
//   - Linux default: the systemd user units in linux/systemd-user (backend_systemd_linux.go).
//     The app shows and controls them; closing it leaves them running.
//
// The dashboard (package dash) shows in its own window on Windows (WebView2, ui_windows.go),
// else in the browser: http://127.0.0.1:9720 (supervisor) or :9721 (systemd; 9720 is
// the standalone app's).
//
//	vrvr [-browser] [-listen ADDR] [-standalone] [-base DIR] [-vrchat-dir DIR]
//	vrvr setup [-yes]      Linux: list (or make) Set up / Repair's changes (setup_linux.go)
//	vrvr update-deps       Linux: vrvr-update.service
//	vrvr reapply-stub      Linux: vrvr-stub-watch.service
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vrvr/dash"
)

const version = "0.1.0-alpha.1"

func main() {
	// deno checks for its own updates daily (dl.deno.land); the app updates deno itself, and
	// help/network.md promises no other requests. Inherited by everything the app starts.
	os.Setenv("DENO_NO_UPDATE_CHECK", "1")
	if code, ok := subcommand(os.Args[1:]); ok {
		os.Exit(code)
	}
	browser := flag.Bool("browser", false, "show the dashboard in the browser instead of a window")
	listen := flag.String("listen", "", "dashboard address for the browser (default 127.0.0.1:9720, or :9721 with systemd)")
	standalone := flag.Bool("standalone", false, "Linux: run the programs itself instead of using the systemd units (tests)")
	base := flag.String("base", defaultBase(), "standalone: folder for everything the app keeps")
	vrchat := flag.String("vrchat-dir", "", "standalone: VRChat's AppData folder (default: found automatically); for tests")
	noOpen := flag.Bool("no-open", false, "browser mode: don't open the page")
	// Tests next to another running setup only: VRChat's stub always asks 9698.
	flag.IntVar(&proxyPort, "proxy-port", 9698, "standalone: proxy port (tests only)")
	flag.IntVar(&potPort, "pot-port", 4416, "standalone: PO token server port (tests only)")
	flag.Parse()

	useSystemd := systemdAvailable && !*standalone
	if *listen == "" {
		*listen = "127.0.0.1:9720"
		if useSystemd {
			*listen = "127.0.0.1:9721"
		}
	}
	logDir := filepath.Join(*base, "logs")
	if useSystemd {
		logDir = filepath.Join(os.Getenv("HOME"), ".local/state/vrvr")
	} else {
		appDir = filepath.Join(*base, "app")
		os.MkdirAll(appDir, 0o755)
		os.MkdirAll(filepath.Join(*base, "state"), 0o755)
	}
	os.MkdirAll(logDir, 0o755)
	dash.AppLog = filepath.Join(logDir, "app.log")
	if lf, err := os.OpenFile(filepath.Join(logDir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, lf))
	}

	// One instance: the dashboard port doubles as the lock. A second launch asks the first
	// to bring its window forward, or opens the page when it has none.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		if askFocus(*listen) {
			log.Printf("already running: brought its window forward")
			return
		}
		log.Printf("%s is taken: already running? opening the page", *listen)
		openURL("http://" + *listen)
		return
	}

	var b backend
	if useSystemd {
		log.Printf("vrvr %s starting (systemd units)", version)
		s, err := newSystemd()
		if err != nil {
			log.Fatal(err)
		}
		b = s
	} else {
		log.Printf("vrvr %s starting in %s", version, *base)
		s, err := newSupervisor(*base, *vrchat)
		if err != nil {
			log.Fatal(err)
		}
		b = s
	}

	dash.Init(b, b.Paths())
	dash.AppInfo = func() any { return info(b) }
	handler := dash.Handler(map[string]http.HandlerFunc{"/api/app": handleApp(b)})
	sampling := make(chan struct{})
	dash.StartSampling(sampling)
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)

	ctx, cancel := context.WithCancel(context.Background())
	go b.Run(ctx)
	go updateLoop(ctx, b.Paths().State)

	showUI(handler, "http://"+*listen, *browser, *noOpen) // returns when the window closes or on Ctrl+C

	log.Print("quitting")
	cancel()
	close(sampling)
	b.Shutdown()
	srv.Close()
	finishRemove() // after a Remove: what the window and the app wrote since
	log.Print("stopped")
}

// askFocus asks the app already serving on addr to show its window.
func askFocus(addr string) bool {
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/app", strings.NewReader(`{"action":"focus"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Vrc-Dash", "1")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
