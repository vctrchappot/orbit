//go:build !windows

package helper

import (
	"errors"
	"fmt"
	"net"
	"os"
)

// DefaultDirs are the places the installer sets up.
func DefaultDirs() Dirs {
	return Dirs{
		Config: "/etc/orbit-helper/config.json",
		State:  "/var/lib/orbit-helper",
		Log:    "/var/log/orbit-helper.log",
		Socket: "/var/run/orbit-helper/helper.sock",
	}
}

func prepareSocketDir(dir string, _ Config) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}

func restrictSocket(path string, cfg Config) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return os.Chown(path, cfg.UID, -1)
}

// checkPeer asks the kernel who is on the other end.
func checkPeer(conn net.Conn, cfg Config) error {
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a local connection")
	}
	uid, err := peerUID(unix)
	if err != nil {
		return err
	}
	if uid != cfg.UID && uid != 0 {
		return fmt.Errorf("user %d is not allowed", uid)
	}
	return nil
}

// TrustedDir has nothing to check here: only root can write to these places.
func TrustedDir(string) error { return nil }
