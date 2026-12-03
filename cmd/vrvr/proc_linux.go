package main

// Linux: for running and testing the app here. The Linux setup people use is the systemd one
// in linux/; the app keeps its own folder so the two don't share state.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"vrvr/dash"
)

func hidden(cmd *exec.Cmd) *exec.Cmd {
	// End with the app (no job objects here): the kernel sends SIGKILL when the app's thread exits.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd
}

func killChildrenWithUs() error { return nil }

func procRunning(substr string) bool {
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		b, err := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		if err == nil && strings.Contains(string(b), substr) {
			return true
		}
	}
	return false
}

func vrchatRunning() bool             { return dash.VRChatPID() > 0 }
func programRunning(name string) bool { return procRunning(name) }

func openFolder(dir string) error { return exec.Command("xdg-open", dir).Start() }
func openURL(url string) error    { return exec.Command("xdg-open", url).Start() }

func defaultBase() string {
	if d := os.Getenv("VRVR_HOME"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".local/share/vrvr-standalone")
}

// vrchatDir: VRChat's AppData folder inside its Proton prefix, in whichever Steam library has it.
func vrchatDir() string { return dash.VRChatDir(os.Getenv("HOME")) }
