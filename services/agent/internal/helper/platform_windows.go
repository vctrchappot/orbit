package helper

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DefaultDirs are the places the installer sets up.
func DefaultDirs() Dirs {
	base := `C:\ProgramData\OrbitHelper`
	return Dirs{Config: base + `\config.json`, State: base + `\state`, Log: base + `\helper.log`, Socket: base + `\run\helper.sock`}
}

const adminsOnly = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// protect replaces the access list of a file or directory. The user of the
// agent gets the given rights, SYSTEM and administrators get all.
func protect(path, sid, rights string) error {
	sddl := adminsOnly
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

// TrustedDir refuses a directory that an ordinary account made. Everybody may
// create one in ProgramData, and its owner can always give themselves access
// again, whatever the access list says.
func TrustedDir(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	// SYSTEM, the administrators and Windows' own installer.
	if s := owner.String(); s == "S-1-5-18" || s == "S-1-5-32-544" || s == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" {
		return nil
	}
	return fmt.Errorf("%s belongs to an ordinary account, so its content cannot be trusted. Look at it, delete it and try again", path)
}

// ProtectDir makes a directory that only SYSTEM and administrators can open.
func ProtectDir(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:BA" + adminsOnly)
	if err != nil {
		return err
	}
	// Protected from the first moment, so nobody can put anything in before.
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	if err := TrustedDir(path); err != nil {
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
