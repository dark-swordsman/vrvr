package dash

import "testing"

func TestRestreamFellBack(t *testing.T) {
	for _, c := range []struct {
		line string
		want bool
	}{
		{"resolve (youtube, avpro=True, cap=1080) U: sabr 1080p: ok (2.1 s) -> ok", false},
		{"resolve (youtube, avpro=True, cap=1080) U: sabr 1080p: extract: x (3.0 s); no cookies: hls link ok 200; relayed -> ok", true},
		{"resolve (youtube, avpro=True, cap=1080) U: sabr 1080p: limit: Sign in (3.0 s); sabr with cookies: ok (5.0 s) -> ok", false},
		{"resolve (youtube, avpro=True, cap=1080) U: sabr 1080p: limit: x (3.0 s); sabr with cookies: limit: y (4.0 s); no cookies: hls link ok 200 -> ok", true},
		{"resolve (youtube, avpro=True, cap=1080) U: sabr 1080p: extract: x; no cookies: failed -> FAILED", false},
		{"resolve (youtube, avpro=True, cap=1080, quality=hls) U: no cookies: hls link ok 200 -> ok", false},
	} {
		if got := restreamFellBack(c.line); got != c.want {
			t.Errorf("restreamFellBack(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}
