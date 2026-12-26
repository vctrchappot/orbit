package helper

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Somebody else may have made the directory before the installer.
func TestForeignDirectoryIsRefused(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	if !token.IsElevated() {
		t.Skip("needs administrator rights")
	}
	path := filepath.Join(t.TempDir(), "OrbitHelper")
	if err := TrustedDir(path); err != nil {
		t.Fatal("a missing directory:", err)
	}
	for range 2 { // new, then its own
		if err := ProtectDir(path); err != nil {
			t.Fatal(err)
		}
	}
	me, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, me.User.Sid, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if TrustedDir(path) == nil || ProtectDir(path) == nil {
		t.Fatal("a directory of an ordinary account is trusted")
	}
}
