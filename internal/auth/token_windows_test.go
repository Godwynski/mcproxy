package auth

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestTokenCacheWindowsPermissions(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Grant access to all authenticated users on a disposable directory.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FR;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	assertPrivate := func(t *testing.T, path string) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("cache inherits directory access: control=%#x, err=%v", control, err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if acl == nil || acl.AceCount != 1 {
			t.Fatalf("expected an ACL with exactly one allowed user, got %v", acl)
		}
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, 0, &entry); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(user.User.Sid) {
			t.Fatal("the only allowed user should be the process owner")
		}
	}

	t.Run("new cache and replacement", func(t *testing.T) {
		path := filepath.Join(dir, "new.json")
		for _, token := range []string{"first", "refreshed"} {
			if err := Save(path, validToken(token)); err != nil {
				t.Fatal(err)
			}
			assertPrivate(t, path)
			got, err := Load(path)
			if err != nil || got.AccessToken != token {
				t.Fatalf("cache failed to round trip: %v", err)
			}
		}
	})

	t.Run("existing inherited permissions", func(t *testing.T) {
		path := filepath.Join(dir, "legacy.json")
		data, err := json.Marshal(validToken("legacy"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		src, err := TokenSource(path, &out)
		if err != nil {
			t.Fatal(err)
		}
		assertPrivate(t, path)
		got, err := src.Token()
		if err != nil || got.AccessToken != "legacy" || out.Len() != 0 {
			t.Fatalf("legacy cache should work without signing in again: %v", err)
		}
	})
}
