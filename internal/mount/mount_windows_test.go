//go:build windows

package mount_test

import (
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/mount"
)

// onlyUser fails unless path's ACL is protected from inheritance and holds a
// single entry, for the current user.
func onlyUser(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("%s: ACL inherits from its parent", path)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if acl.AceCount != 1 {
		t.Fatalf("%s: ACL has %d entries, want only the user's", path, acl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !sid.Equals(user.User.Sid) {
		t.Errorf("%s: ACL grants %s, want the user %s", path, sid, user.User.Sid)
	}
}

func TestMountIsForTheUserOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kith")
	m, err := mount.Create(dir, kvfile.JSON)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Remove()
	if err := m.Write(map[string]string{"A": "1"}); err != nil {
		t.Fatal(err)
	}
	onlyUser(t, dir)
	onlyUser(t, m.Path)
}
