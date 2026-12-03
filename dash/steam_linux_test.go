package dash

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVRChatDir(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".local/share/Steam")
	lib1, lib2 := filepath.Join(home, "Games"), filepath.Join(home, "data/Games")
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "config/config.vdf"), `"InstallConfigStore" { }`)
	write(filepath.Join(root, "steamapps/libraryfolders.vdf"), `"libraryfolders"
{
	"0" { "path" "`+root+`" "apps" { } }
	"1" { "path" "`+lib1+`" "apps" { "70" "1" } }
	"2" { "path" "`+lib2+`" "apps" { "438100" "123" } }
}`)
	t.Setenv("VRCHAT_DIR", "")
	if got := VRChatDir(home); got != "" {
		t.Fatalf("no prefix yet: got %q", got)
	}
	// a stale prefix in lib1 loses to the library that lists VRChat
	os.MkdirAll(filepath.Join(lib1, vrchatPrefix), 0o755)
	want := filepath.Join(lib2, vrchatPrefix)
	os.MkdirAll(want, 0o755)
	if got := VRChatDir(home); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if libs := steamLibraries(home); len(libs) != 3 || libs[0] != lib2 {
		t.Fatalf("libraries %v", libs)
	}
	t.Setenv("VRCHAT_DIR", "/x")
	if got := VRChatDir(home); got != "/x" {
		t.Fatalf("override: got %q", got)
	}
}
