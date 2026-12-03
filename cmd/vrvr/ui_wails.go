//go:build windows || (linux && cgo)

package main

// The app's own window: Wails with WebView2 on Windows (built into Windows 10 and 11) and
// WebKitGTK on Linux (webkit2gtk-4.1; built with cgo and -tags desktop,production,webkit2_41,
// see build.sh). Builds without cgo on Linux use ui_other.go (browser only).

import (
	"context"
	_ "embed"
	"log"
	"net/http"
	"os"
	"os/signal"
	goruntime "runtime"
	"syscall"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// icon.png is linux/desktop/vrvr.svg at 256 px (rsvg-convert -w 256 -h 256). On
// Wayland KDE shows the icon of the .desktop file matching ProgramName (the app id) instead.
//
//go:embed icon.png
var icon []byte

// GTK wants its main loop on the process's main thread: keep main() there.
func init() { goruntime.LockOSThread() }

// haveDisplay: Linux needs a graphical session for the window (GTK exits the process without one).
func haveDisplay() bool {
	return goruntime.GOOS != "linux" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
}

// showUI opens the dashboard in the app's own window and returns when it closes (or on Ctrl+C /
// SIGTERM). With -browser, or when the window can't be created, it opens the page at url in the
// browser and waits for Ctrl+C or SIGTERM instead.
func showUI(handler http.Handler, url string, browser, noOpen bool) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	if !browser && haveDisplay() {
		var wctx context.Context
		ready := make(chan struct{})
		go func() {
			<-sig
			select {
			case <-ready:
				runtime.Quit(wctx)
			default:
				os.Exit(1)
			}
		}()
		err := wails.Run(&options.App{
			Title:     "VR Video Resolver",
			Width:     1280,
			Height:    900,
			MinWidth:  480,
			MinHeight: 400,
			// Wails on Linux caps the window at the size of the monitor it opened on when these
			// are 0, so it couldn't grow after moving to a bigger screen: set no real limit.
			MaxWidth:         16384,
			MaxHeight:        16384,
			AssetServer:      &assetserver.Options{Handler: handler},
			BackgroundColour: &options.RGBA{R: 9, G: 8, B: 13, A: 255}, // the page's dark --surface-0
			Linux:            &linux.Options{Icon: icon, ProgramName: "vrvr"},
			OnStartup: func(ctx context.Context) {
				wctx = ctx
				focusWindow = func() bool {
					runtime.WindowUnminimise(ctx)
					runtime.WindowShow(ctx)
					return true
				}
				close(ready)
			},
			SingleInstanceLock: &options.SingleInstanceLock{
				UniqueId: "b7f6c1e2-vrvr",
				OnSecondInstanceLaunch: func(options.SecondInstanceData) {
					if wctx != nil {
						runtime.WindowUnminimise(wctx)
						runtime.WindowShow(wctx)
					}
				},
			},
		})
		if err == nil {
			return
		}
		log.Print("window: ", err, "; using the browser")
	}
	if !noOpen {
		openURL(url)
	}
	<-sig
}
