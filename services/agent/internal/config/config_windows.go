//go:build windows

package config

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func defaultPath() string {
	dir, err := os.UserConfigDir() // %APPDATA%
	if err != nil {
		return `.\agent.json`
	}
	return filepath.Join(dir, "ComputeHub", "agent.json")
}

// restrictToOwner replaces the file's inherited DACL with a protected one that
// grants full control only to the current user and LocalSystem. POSIX 0600 has
// no effect on NTFS, so this is the Windows equivalent for the agent token.
func restrictToOwner(path string) error {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("resolve current user SID: %w", err)
	}
	sddl := fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)", tu.User.Sid.String())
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

// DefaultLogPath is used by the windowless agent build, which has no console.
func DefaultLogPath() string {
	dir, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "ComputeHub", "agent.log")
}
