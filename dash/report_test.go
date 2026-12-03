package dash

import (
	"os"
	"strings"
	"testing"
)

func TestScrub(t *testing.T) {
	home, _ := os.UserHomeDir()
	in := strings.Join([]string{
		"poToken: MllvOQxqKslBKG971Lf4uXk_CImLFHRuUjDBPlB6UVcYw6GGzZOYyfH4xWj_HSJfdRijKuDZ71Kn6rQ3J25",
		"resolve (youtube) https://music.youtube.com/watch?v=xG9mbv8qQYQ&si=LNLIsn5FJTQUPns4&drli=1: ok",
		"https://www.youtube.com/watch?v=y64TIH-mDTo&pp=ygUYdGhlc2Ugd29yZHMgYmFkZ2VyIHJlbWl4: ok",
		"probe https://rr3---sn-abc.googlevideo.com/videoplayback?expire=1&ei=x&ip=203.0.113.7&itag=248&sig=AAA",
		"open " + home + "/.local/share/vrvr/x and /home/someone/y and C:\\Users\\Alice\\AppData",
		"Cookie: SAPISID=abc; __Secure-3PSID=def",
		"from 192.168.1.20 and 2a02:1234:5678::9 at 05:12:33, local 127.0.0.1:9698, ::1",
		"yt-dlp 2026.11.30.123456, deno 2.1.4, mail me@example.com, usr_01234567-89ab-cdef-0123-456789abcdef",
		"steamapps/compatdata/438100 userdata/123456789/config 76561198000000000",
		"sha256 " + strings.Repeat("ab", 32),
		`Generated IntegrityToken: {"integrityToken":"W5j47smez87xsvssUGlsYJgDOt/2Q8HAnabwqcy8pejBZm9dXd7G9h3gU3WrQAtKOhkDBVhMr6Fpq3Tf0y/cegKk","estimatedTtlSecs":43200}`,
		`{"n":3,"key":"x"} PRESSURE_VESSEL_IMPORT_OPENXR_1_RUNTIMES=1 visitorData: CgtabcDEF123xyz`,
	}, "\n")
	out := Scrub(in, false)
	for _, bad := range []string{"MllvOQ", "LNLIsn5", "ygUYdG", "203.0.113.7", "rr3---sn", "sig=AAA", home,
		"someone", "Alice", "abc;", "def", "192.168.1.20", "2a02:", "me@example.com", "usr_0123", "123456789/", "76561198000000000", "CgtabcDEF", "W5j47smez"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q left in:\n%s", bad, out)
		}
	}
	for _, keep := range []string{"v=xG9mbv8qQYQ", "itag 248", "05:12:33", "127.0.0.1:9698", "::1", "2026.11.30.123456",
		"2.1.4", "compatdata/438100", `"n":3`, "PRESSURE_VESSEL_IMPORT_OPENXR_1_RUNTIMES=1", `"estimatedTtlSecs":43200`, strings.Repeat("ab", 32), "~/.local/share/vrvr/x"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q missing from:\n%s", keep, out)
		}
	}
	hid := Scrub("POT for xG9mbv8qQYQ\nsabr xG9mbv8qQYQ-1440: ready\nhttps://youtu.be/g--mG9tD-Sg", true)
	if strings.Contains(hid, "xG9mbv8qQYQ") || strings.Contains(hid, "g--mG9tD-Sg") || !strings.Contains(hid, "sabr <video 1>-1440") || !strings.Contains(hid, "<video 2>") {
		t.Errorf("videos not hidden:\n%s", hid)
	}
}

func TestCookieFailed(t *testing.T) {
	for m, want := range map[string]bool{
		"resolve (youtube, avpro=True, cap=1080) https://youtu.be/x: cookies: hls link ok 206; relayed -> ok":                                                                     false,
		"resolve (youtube, avpro=True, cap=1080) https://youtu.be/x: cookies: ERROR: could not find firefox cookies database; no cookies: hls link ok 206 -> ok":                  true,
		"resolve (youtube, avpro=True, cap=1080) https://youtu.be/x: no cookies: ERROR: boom; progressive: mp4 link ok 206 -> ok":                                                 false,
		"resolve (youtube, avpro=True, cap=1440) https://youtu.be/x: sabr 1440p: limit: Sign in (3 s); sabr with cookies: ok (5 s) -> ok":                                         false,
		"resolve (youtube, avpro=True, cap=1440) https://youtu.be/x: sabr 1440p: limit: x (3 s); sabr with cookies: extract: no cookies db (1 s); cookies: hls link ok 206 -> ok": true,
		"resolve (youtube, avpro=True, cap=1080) https://youtu.be/x: mp4 cookies: ERROR: x; mp4 no cookies: mp4 link ok 206 -> ok":                                                true,
	} {
		if got := cookieFailed(m); got != want {
			t.Errorf("cookieFailed(%q) = %v", m, got)
		}
	}
}
