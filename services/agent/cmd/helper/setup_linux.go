package main

import (
	"errors"
	"os"

	"github.com/vctr/compute-hub/services/agent/internal/helper"
)

const (
	serviceFile = "/etc/systemd/system/orbit-helper.service"
	shortcut    = "/usr/local/sbin/orbit-helper"
)

var extraFiles = []string{shortcut}

// serviceText gives the service only what SSH and firewall changes need.
func serviceText(program string) string {
	return `[Unit]
Description=Orbit helper (optional, changes SSH and firewall settings)
Documentation=https://github.com/vctrchappot/orbit/blob/main/docs/security.md

[Service]
Type=simple
ExecStart=` + program + ` serve
Restart=on-failure
RestartSec=5
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=-/etc/ssh -/etc/ufw -/etc/default -/etc/firewalld /etc/orbit-helper /var/lib/orbit-helper /var/log /run
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectClock=yes
ProtectControlGroups=yes
ProtectKernelLogs=yes
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
SystemCallArchitectures=native
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_CHOWN CAP_FOWNER
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
# It talks to this machine only.
IPAddressDeny=any
IPAddressAllow=localhost

[Install]
WantedBy=multi-user.target
`
}

func startService() error {
	_ = os.Remove(shortcut)
	return errors.Join(os.Symlink(helper.Program(), shortcut), run("systemctl", "daemon-reload"), run("systemctl", "enable", "--now", "orbit-helper.service"))
}

func stopService() error {
	if _, err := os.Stat(serviceFile); err != nil {
		return nil
	}
	return run("systemctl", "disable", "--now", "orbit-helper.service")
}
