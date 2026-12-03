package main

import (
	"encoding/csv"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// hidden: no console window for a child process (the app has none to share).
func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return cmd
}

// killChildrenWithUs puts the app in a job object that ends every process in it when the app's
// handle closes (the app exits or crashes). Children inherit the job, and so do theirs.
func killChildrenWithUs() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}

// running reports whether a process with this image name runs (e.g. "VRChat.exe").
func running(image string) bool {
	out, err := hidden(exec.Command("tasklist", "/FO", "CSV", "/NH", "/FI", "IMAGENAME eq "+image)).Output()
	if err != nil {
		return false
	}
	rows, _ := csv.NewReader(strings.NewReader(string(out))).ReadAll()
	for _, r := range rows {
		if len(r) > 0 && strings.EqualFold(r[0], image) {
			return true
		}
	}
	return false
}

func vrchatRunning() bool             { return running("VRChat.exe") }
func programRunning(name string) bool { return running(name + ".exe") }

func openFolder(dir string) error { return exec.Command("explorer.exe", dir).Start() }

func openURL(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func defaultBase() string {
	if d := os.Getenv("VRVR_HOME"); d != "" {
		return d
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		local = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
	}
	return filepath.Join(local, "vrvr")
}

// vrchatDir: %USERPROFILE%\AppData\LocalLow\VRChat\VRChat (logs; Tools\yt-dlp.exe).
func vrchatDir() string {
	low, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppDataLow, 0)
	if err != nil {
		low = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "LocalLow")
	}
	return filepath.Join(low, "VRChat", "VRChat")
}
