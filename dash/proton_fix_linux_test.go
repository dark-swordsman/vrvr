package dash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixLaunchOptions(t *testing.T) {
	h := "/home/u"
	nv, rt := "/home/u/.local/share/vrchat-nvdec/gstreamer-1.0", "/home/u/.local/share/vrchat-gst-rtsp/gstreamer-1.0"
	cases := []struct {
		name, in   string
		nvdec, rts bool
		want       string
	}{
		{"empty", "", true, false, "GST_PLUGIN_PATH=" + nv + " GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 %command%"},
		{"no %command%: words become arguments", "-screen-width 1920", true, false,
			"GST_PLUGIN_PATH=" + nv + " GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 %command% -screen-width 1920"},
		{"keeps others, replaces :MAX, adds folder after an existing one (~ form recognised)",
			"FOO=1 GST_PLUGIN_FEATURE_RANK=x:1,avdec_vp9:MAX GST_PLUGIN_PATH=~/.local/share/vrchat-gst-rtsp/gstreamer-1.0 ~/wrap.sh -q %command% --arg",
			true, true,
			"FOO=1 GST_PLUGIN_FEATURE_RANK=x:1,avdec_vp9:257 GST_PLUGIN_PATH=~/.local/share/vrchat-gst-rtsp/gstreamer-1.0:" + nv + " ~/wrap.sh -q %command% --arg"},
		{"already right", "GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 GST_PLUGIN_PATH=" + rt + ":" + nv + " %command%", true, true,
			"GST_PLUGIN_FEATURE_RANK=avdec_vp9:257 GST_PLUGIN_PATH=" + rt + ":" + nv + " %command%"},
		{"rtsp only: no rank change", "A=1 %command%", false, true, "A=1 GST_PLUGIN_PATH=" + rt + " %command%"},
	}
	for _, c := range cases {
		if got := fixLaunchOptions(c.in, h, c.nvdec, c.rts); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestNvdecUpdateAndGLSwitch(t *testing.T) {
	home := t.TempDir()
	old := VrcnvdecSrc
	VrcnvdecSrc = []byte("plugin source v2")
	defer func() { VrcnvdecSrc = old }()
	for _, f := range []string{"gstreamer-1.0/libgstvrcnvdec.so", "lib/libgstnvcodec.so"} {
		p := filepath.Join(nvdecDir(home), f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, nil, 0o644)
	}
	find := func(id string) ProtonFix {
		for _, f := range ProtonFixes(home) {
			if f.ID == id {
				return f
			}
		}
		t.Fatalf("no fix %q", id)
		return ProtonFix{}
	}
	// installed without a hash (an older app, or install.sh): outdated, and the switch waits for it
	if nvdecCurrent(home) {
		t.Fatal("plugin without a hash reads as current")
	}
	if g := find("glconvert"); g.State != "blocked" {
		t.Fatalf("switch with an outdated plugin: %+v", g)
	}
	os.WriteFile(nvdecHashFile(home), []byte(vrcnvdecHash()+"\n"), 0o644)
	if !nvdecCurrent(home) {
		t.Fatal("matching hash reads as outdated")
	}
	if g := find("glconvert"); g.State != "optional" || g.Action != "Turn on" {
		t.Fatalf("switch off: %+v", g)
	}
	if _, err := ApplyProtonFix(home, "glconvert", nil); err != nil || !fileExists(glConvertFile(home)) {
		t.Fatalf("turn on: %v", err)
	}
	if g := find("glconvert"); g.Action != "Turn off" {
		t.Fatalf("switch on: %+v", g)
	}
	if _, err := ApplyProtonFix(home, "glconvert", nil); err != nil || fileExists(glConvertFile(home)) {
		t.Fatalf("turn off: %v", err)
	}
	// a newer app: outdated again; with the switch on, the row says to update
	VrcnvdecSrc = []byte("plugin source v3")
	os.WriteFile(glConvertFile(home), nil, 0o644)
	if g := find("glconvert"); g.State != "todo" || !strings.Contains(g.Detail, "Update") {
		t.Fatalf("switch on with an outdated plugin: %+v", g)
	}
}
