//go:build !windows && !(linux && cgo)

package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

// showUI: the page is already served at url; open it and wait for Ctrl+C or SIGTERM.
func showUI(_ http.Handler, url string, _ bool, noOpen bool) {
	log.Printf("dashboard: %s", url)
	if !noOpen {
		openURL(url)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}
