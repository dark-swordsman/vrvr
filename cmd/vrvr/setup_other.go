//go:build !linux

package main

import "errors"

// Set up / Repair, its command-line helpers and the Proton fixes are Linux only (setup_linux.go).
func subcommand(args []string) (code int, ok bool) { return 0, false }

// Remove is Linux only too (remove_linux.go); on Windows closing the app puts VRChat's
// yt-dlp.exe back and the folder can simply be deleted.
func finishRemove() {}

func protonFixes() (any, error)                { return nil, errors.New("Proton fixes: Linux only") }
func applyProtonFix(id string) (string, error) { return "", errors.New("Proton fixes: Linux only") }
