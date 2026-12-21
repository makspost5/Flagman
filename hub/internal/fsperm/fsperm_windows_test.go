//go:build windows

package fsperm

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// aclOf returns whether path's DACL is protected and the SIDs of its entries.
func aclOf(t *testing.T, path string) (protected bool, sids []string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("%s: ACE %d has type %d, want allow only", path, i, ace.Header.AceType)
		}
		sids = append(sids, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String())
	}
	return control&windows.SE_DACL_PROTECTED != 0, sids
}

func onlyAllowed(t *testing.T, path string, sids []string) {
	t.Helper()
	want, err := allowed()
	if err != nil {
		t.Fatal(err)
	}
	ok := map[string]bool{}
	for _, s := range want {
		ok[s.String()] = true
	}
	if len(sids) == 0 {
		t.Fatalf("%s: no entries: nobody could open it", path)
	}
	seen := map[string]bool{}
	for _, s := range sids {
		if !ok[s] {
			t.Errorf("%s: entry for %s, want only %v", path, s, ok)
		}
		seen[s] = true
	}
	if !seen[want[0].String()] {
		t.Errorf("%s: no entry for the current user %s", path, want[0])
	}
}

// Users (S-1-5-32-545) on the parent must not reach the directory, the files already in it
// or the files made after.
func TestPrivateDir(t *testing.T) {
	parent := t.TempDir()
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	// Add Users to what the parent already has (not protected: as a profile folder).
	sd, err := windows.GetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	merged, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(users)},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION,
		nil, nil, merged, nil); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(parent, "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(dir, "before.key")
	if err := os.WriteFile(before, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, sids := aclOf(t, before); !contains(sids, users.String()) {
		t.Fatalf("setup: Users did not reach the file: %v", sids)
	}

	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	after := filepath.Join(dir, "after.key")
	if err := os.WriteFile(after, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	protected, sids := aclOf(t, dir)
	if !protected {
		t.Error("the directory still inherits from its parent")
	}
	onlyAllowed(t, dir, sids)
	for _, f := range []string{before, after} {
		_, sids := aclOf(t, f)
		onlyAllowed(t, f, sids)
		if _, err := os.ReadFile(f); err != nil {
			t.Errorf("the owner cannot read %s: %v", f, err)
		}
	}
	// Twice is fine (every start of the hub does it).
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "owner.key")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrivateFile(f); err != nil {
		t.Fatal(err)
	}
	protected, sids := aclOf(t, f)
	if !protected {
		t.Error("the file still inherits from its folder")
	}
	onlyAllowed(t, f, sids)
	if err := os.WriteFile(f, []byte("y"), 0o600); err != nil {
		t.Errorf("the owner cannot write it: %v", err)
	}
	if err := PrivateFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing file: no error")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
