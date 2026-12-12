package keys

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows" //nolint:depguard // the access list of a key file is part of this package
)

// Protect gives the current user, and nobody else, access to the file or
// directory, as OpenSSH for Windows requires of a private key: the user becomes
// the owner, and the access list loses what it inherited.
func Protect(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("protect %q: %w", path, err)
	}
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("protect %q: find the current user: %w", path, err)
	}
	user := token.User.Sid

	inheritance := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inheritance = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("protect %q: build the access list: %w", path, err)
	}
	// The access list first: it gives the right to take ownership.
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	if err != nil {
		return fmt.Errorf("protect %q: set the access list: %w", path, err)
	}

	// A program run as administrator makes files that the Administrators own.
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("protect %q: read the owner: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("protect %q: read the owner: %w", path, err)
	}
	if owner.Equals(user) {
		return nil
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION, user, nil, nil, nil)
	if err != nil {
		return fmt.Errorf("protect %q: make the current user its owner: %w", path, err)
	}
	return nil
}
