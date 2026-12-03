package main

import "testing"

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "0.1.0", true}, {"0.1.0", "0.1.0", false}, {"v0.1.0", "0.1.0", false},
		{"v0.0.9", "0.1.0", false}, {"v0.1.1", "0.1.0", true}, {"v1.0", "0.9.9", true},
		{"v0.1.0.1", "0.1.0", true}, {"v0.1", "0.1.0", false}, {"nightly-5", "0.1.0", true},
		{"v0.1.0-alpha.2", "0.1.0-alpha.1", true}, {"v0.1.0-alpha.1", "0.1.0-alpha.1", false},
		{"v0.1.0-alpha.10", "0.1.0-alpha.9", true}, {"v0.1.0", "0.1.0-alpha.3", true},
		{"v0.1.0-alpha.3", "0.1.0", false}, {"v0.1.0-beta.1", "0.1.0-alpha.5", true}, {"v0.2.0-alpha.1", "0.1.0", true},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
