package helper

import (
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// DefaultDirs are the places the installer sets up.
func DefaultDirs() Dirs {
	base := `C:\ProgramData\OrbitHelper`
	return Dirs{Config: base + `\config.json`, State: base + `\state`, Log: base + `\helper.log`, Socket: base + `\run\helper.sock`}
}

// protect replaces the access list of a file or directory. The user of the
// agent gets the given rights, SYSTEM and administrators get all.
func protect(path, sid, rights string) error {
	sddl := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if sid != "" {
		if !strings.HasPrefix(sid, "S-1-") {
			return fmt.Errorf("invalid account id %q", sid)
		}
		sddl += "(A;;" + rights + ";;;" + sid + ")"
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// ProtectDir lets only SYSTEM and administrators in.
func ProtectDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return protect(path, "", "")
}

func prepareSocketDir(dir string, cfg Config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return protect(dir, cfg.User, "0x1200a9") // list and traverse
}

func restrictSocket(path string, cfg Config) error {
	return protect(path, cfg.User, "GRGW")
}

// checkPeer has nothing to ask on Windows: the access list of the socket
// already decided who can connect. Every change still needs a signature.
func checkPeer(net.Conn, Config) error { return nil }
