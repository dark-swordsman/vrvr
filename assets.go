// Package resolver holds the files the desktop app (cmd/vrvr) carries inside its
// executable and writes out: the proxy and SABR worker, the bgutil patch and the VRChat stub;
// on Linux also the systemd user units and the start menu entry that Set up installs. Build the
// stub first (build.sh does): stub/yt-dlp.exe is not in git.
package resolver

import (
	"embed"
	_ "embed"
)

var (
	//go:embed scripts/vrvr-proxy.py
	Proxy []byte
	//go:embed scripts/vrvr-sabr-worker.py
	Worker []byte
	//go:embed scripts/vrvr-bgutil-patch.py
	BgutilPatch []byte
	//go:embed stub/yt-dlp.exe
	Stub []byte

	// Units is linux/systemd-user: the user units Set up installs.
	//go:embed linux/systemd-user/*
	Units embed.FS
	//go:embed linux/desktop/vrvr.desktop
	Desktop []byte
	//go:embed linux/desktop/vrvr.svg
	Icon []byte
	// Vrcnvdec is the NVDEC wrapper plugin's source; the Proton fixes build it on the user's machine.
	//go:embed linux/proton/vrchat-nvdec/vrcnvdec.c
	Vrcnvdec []byte
)
