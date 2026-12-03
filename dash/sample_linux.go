package dash

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var lastCPU struct {
	pid   int
	ticks float64
	at    time.Time
}

// VRChatPID finds VRChat (under Proton) in /proc; 0 when it isn't running.
func VRChatPID() int {
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		if err == nil && strings.Contains(string(b), "VRChat.exe") && !strings.Contains(string(b), "vrvr") {
			return pid
		}
	}
	return 0
}

// cpuCores returns VRChat's CPU use since the previous call, in cores.
func cpuCores(pid int) float64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndex(s, ")")+2:])
	ut, _ := strconv.ParseFloat(f[11], 64)
	st, _ := strconv.ParseFloat(f[12], 64)
	ticks, now := ut+st, time.Now()
	cores := 0.0
	if lastCPU.pid == pid && now.Sub(lastCPU.at) > 0 {
		cores = (ticks - lastCPU.ticks) / 100 / now.Sub(lastCPU.at).Seconds()
	}
	lastCPU.pid, lastCPU.ticks, lastCPU.at = pid, ticks, now
	return cores
}

func decodeMode(pid int) (string, int) {
	maps, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/maps")
	n := 0
	comms, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/task/*/comm")
	for _, c := range comms {
		b, _ := os.ReadFile(c)
		name := string(b)
		for _, p := range []string{"av:h264", "av:vp9", "av:av1", "av:hevc"} {
			if strings.HasPrefix(name, p) {
				n++
			}
		}
	}
	switch {
	case n > 0:
		return "cpu", n
	case strings.Contains(string(maps), "libgstvrcnvdec") && strings.Contains(string(maps), "libgstnvcodec"):
		return "nvdec", 0
	}
	return "idle", 0
}

func sampleVRChat(s *sample) {
	if pid := VRChatPID(); pid > 0 {
		s.CPU = cpuCores(pid)
		s.Mode, s.Threads = decodeMode(pid)
	}
}

// vrchatEnv: the Proton/GStreamer settings the running game actually got.
func vrchatEnv() map[string]string {
	out := map[string]string{}
	if pid := VRChatPID(); pid > 0 {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		for _, kv := range strings.Split(string(b), "\x00") {
			for _, k := range []string{"GST_PLUGIN_PATH=", "GST_PLUGIN_FEATURE_RANK=", "SOUP_FORCE_HTTP1=", "PROTON_USE_PIPEWIRE=", "GST_DEBUG="} {
				if strings.HasPrefix(kv, k) {
					out[strings.TrimSuffix(k, "=")] = kv[len(k):]
				}
			}
		}
	}
	return out
}

func hideWindow(*exec.Cmd) {}
