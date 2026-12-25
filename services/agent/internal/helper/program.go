package helper

import "runtime"

// Program is where the installer puts the helper: a directory that only
// administrators can write to.
func Program() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/PrivilegedHelperTools/orbit-helper"
	case "windows":
		return `C:\Program Files\OrbitHelper\orbit-helper.exe`
	}
	return "/usr/local/libexec/orbit-helper"
}

// localCommand is what a person types on the device.
func localCommand(goos, args string) string {
	switch goos {
	case "darwin":
		return "sudo /Library/PrivilegedHelperTools/orbit-helper " + args
	case "windows":
		return `(as administrator) & "C:\Program Files\OrbitHelper\orbit-helper.exe" ` + args
	}
	return "sudo orbit-helper " + args
}
