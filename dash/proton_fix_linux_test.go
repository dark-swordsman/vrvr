package dash

import "testing"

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
