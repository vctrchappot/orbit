package main

import "os"

const (
	serviceName = "site.orbit.helper"
	serviceFile = "/Library/LaunchDaemons/" + serviceName + ".plist"
)

var extraFiles []string

func serviceText(program string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + serviceName + `</string>
  <key>ProgramArguments</key><array><string>` + program + `</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>Umask</key><integer>63</integer>
  <key>ProcessType</key><string>Background</string>
  <key>StandardErrorPath</key><string>/var/log/orbit-helper.err</string>
</dict>
</plist>
`
}

func startService() error { return run("/bin/launchctl", "bootstrap", "system", serviceFile) }

func stopService() error {
	if _, err := os.Stat(serviceFile); err != nil {
		return nil
	}
	if run("/bin/launchctl", "print", "system/"+serviceName) != nil {
		return nil // not loaded
	}
	return run("/bin/launchctl", "bootout", "system/"+serviceName)
}
