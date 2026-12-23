// Package installers serves the agent install scripts, so a device needs one
// command and no checkout. The files are copies of scripts/, kept equal by a test.
package installers

import (
	_ "embed"
	"strings"
)

var (
	//go:embed install-agent-macos.sh
	macos string
	//go:embed install-agent-linux.sh
	linux string
	//go:embed install-agent-windows.ps1
	windows string
)

// Script returns the installer for "macos", "linux" or "windows" with the
// release public key filled in. updateKey must be base64 or empty.
func Script(os, updateKey string) (string, bool) {
	switch os {
	case "macos":
		return strings.Replace(macos, `SERVER_UPDATE_KEY=""`, `SERVER_UPDATE_KEY="`+updateKey+`"`, 1), true
	case "linux":
		return strings.Replace(linux, `SERVER_UPDATE_KEY=""`, `SERVER_UPDATE_KEY="`+updateKey+`"`, 1), true
	case "windows":
		return strings.Replace(windows, `$ServerUpdateKey = ''`, `$ServerUpdateKey = '`+updateKey+`'`, 1), true
	}
	return "", false
}
