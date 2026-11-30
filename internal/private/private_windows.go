//go:build windows

package private

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func dirOnly(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s: not a directory", dir)
	}
	return restrict(dir, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
}

func fileOnly(path string) error { return restrict(path, windows.NO_INHERITANCE) }

func user() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// restrict replaces path's ACL with one entry granting the user full
// control, protected from what its parent would pass down. inherit says
// whether a directory passes the entry on to what is created in it.
func restrict(path string, inherit uint32) error {
	sid, err := user()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: fileAllAccess,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil)
}

func check(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New(path + ": its ACL inherits from the folder above")
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if acl == nil || acl.AceCount == 0 {
		return fmt.Errorf("%s: its ACL has no entry for you", path)
	}
	sid, err := user()
	if err != nil {
		return err
	}
	// A directory's inheritable entry may be stored as two, one for itself
	// and one passed down: what matters is that every entry is the user's.
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if got := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !got.Equals(sid) {
			return fmt.Errorf("%s: its ACL grants %s, not only you", path, got)
		}
	}
	return nil
}

// fileAllAccess is FILE_ALL_ACCESS: full control, in the file-specific
// rights a directory can also pass down as one entry (GENERIC_ALL gets
// split in two).
const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
