package dash

import (
	"os/exec"
	"syscall"
)

// Windows decodes video with Media Foundation on the GPU; there's no NVDEC/CPU question to
// answer, so only the GPU charts are sampled.
func sampleVRChat(s *sample) { s.Mode = "n/a" }

func vrchatEnv() map[string]string { return map[string]string{} }

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
