package server

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createOwnerOnly creates the file with a protected DACL that grants full
// access to the current user only. Unix permission bits mean nothing on
// Windows, and the default DACL inherits access for Administrators, SYSTEM
// and sometimes other users from the parent folder. The DACL is read back
// before the token is written: FAT and exFAT volumes store no ACLs at all.
func createOwnerOnly(path string, data []byte) (err error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE|windows.READ_CONTROL, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return &os.PathError{Op: "create", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(path)
		}
	}()
	if err := checkOwnerOnly(h, user.User.Sid); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Close()
}

// checkOwnerOnly reads the DACL back from the open file: it must be
// protected (nothing inherited) with one entry allowing the current user.
func checkOwnerOnly(h windows.Handle, me *windows.SID) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%w: cannot read the file's permissions: %v", ErrNotOwnerOnly, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return fmt.Errorf("%w: the drive keeps no permissions (FAT and exFAT have none)", ErrNotOwnerOnly)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("%w: the file inherits permissions from its folder", ErrNotOwnerOnly)
	}
	if dacl.AceCount != 1 {
		return fmt.Errorf("%w: the file has %d permission entries, not 1", ErrNotOwnerOnly, dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return err
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(me) {
		return fmt.Errorf("%w: the permission entry is not for you", ErrNotOwnerOnly)
	}
	return nil
}
