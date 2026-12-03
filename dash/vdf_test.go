package dash

import "testing"

func TestParseVDF(t *testing.T) {
	m := parseVDF(`"Root"
{
	// comment
	"Apps" { "438100" { "LaunchOptions"		"A=1 B=\"x y\" %command%" "Other" "z" } }
	"k" "v"
}`)
	if got := vdfGet(m, "root", "APPS", "438100", "launchoptions"); got != `A=1 B="x y" %command%` {
		t.Fatalf("launch options: %q", got)
	}
	if got := vdfGet(m, "Root", "k"); got != "v" {
		t.Fatalf("k: %q", got)
	}
	if vdfGet(m, "Root", "missing", "x") != nil {
		t.Fatal("missing key should be nil")
	}
}
