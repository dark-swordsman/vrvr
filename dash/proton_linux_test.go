package dash

import "testing"

func TestEnvAssignments(t *testing.T) {
	got := envAssignments("SOUP_FORCE_HTTP1=1 GST_PLUGIN_PATH=~/a:$HOME/b:/c ~/spout2pw/spout2pw.sh -quiet %command% X=2", "/h")
	if got["GST_PLUGIN_PATH"] != "/h/a:/h/b:/c" || got["SOUP_FORCE_HTTP1"] != "1" || got["X"] != "" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
}

// TestProtonChecksHere prints this machine's rows (run with -v); it never fails.
func TestProtonChecksHere(t *testing.T) {
	for _, c := range protonChecks() {
		t.Logf("%-24s %-7s %s | %s", c.Name, c.Status, c.Value, c.Hint)
	}
}
