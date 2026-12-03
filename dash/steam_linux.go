package dash

import (
	"os"
	"path/filepath"
)

// VRChat's Steam app id and its AppData folder inside a library's Proton prefix.
const (
	vrchatAppID  = "438100"
	vrchatPrefix = "steamapps/compatdata/" + vrchatAppID + "/pfx/drive_c/users/steamuser/AppData/LocalLow/VRChat/VRChat"
)

func steamRoot(home string) string {
	for _, d := range []string{".local/share/Steam", ".steam/root", ".steam/steam"} {
		if _, err := os.Stat(filepath.Join(home, d, "config/config.vdf")); err == nil {
			return filepath.Join(home, d)
		}
	}
	return ""
}

// steamLibraries lists Steam's library folders from steamapps/libraryfolders.vdf, the ones
// that list VRChat (app 438100) first. The Steam folder itself is always included.
func steamLibraries(home string) []string {
	root := steamRoot(home)
	if root == "" {
		root = filepath.Join(home, ".local/share/Steam")
	}
	var with, rest []string
	seen := map[string]bool{}
	add := func(p string, hasVRChat bool) {
		p = filepath.Clean(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		if hasVRChat {
			with = append(with, p)
		} else {
			rest = append(rest, p)
		}
	}
	libs, _ := vdfGet(readVDF(filepath.Join(root, "steamapps/libraryfolders.vdf")), "libraryfolders").(map[string]any)
	for _, v := range libs {
		lib, ok := v.(map[string]any)
		if !ok {
			continue
		}
		p, _ := lib["path"].(string)
		_, has := vdfGet(lib, "apps", vrchatAppID).(string)
		add(p, has)
	}
	add(root, false)
	return append(with, rest...)
}

// VRChatDir is VRChat's AppData folder (output_log_*.txt, Tools/yt-dlp.exe) inside its Proton
// prefix, in whichever Steam library has it; $VRCHAT_DIR overrides. "" when not found
// (VRChat not installed, or never started under Proton).
func VRChatDir(home string) string {
	if d := os.Getenv("VRCHAT_DIR"); d != "" {
		return d
	}
	for _, lib := range steamLibraries(home) {
		d := filepath.Join(lib, vrchatPrefix)
		if _, err := os.Stat(d); err == nil {
			return d
		}
	}
	return ""
}
