package creds

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncFingerprintLeavesMachineLocalOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	v := NewVault()
	v.SetPath(path)
	if err := v.Init("pass phrase", false); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("cred:a", "one"); err != nil {
		t.Fatal(err)
	}
	base := SyncFingerprint(path)
	if !strings.HasPrefix(base, "cred:1:") {
		t.Fatalf("fingerprint %q", base)
	}
	for _, acct := range []string{CatalogTokenAccount("c1"), "bitwarden:b1:master", "keepass:k1:master", "sync:passphrase"} {
		if err := v.Put(acct, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if got := SyncFingerprint(path); got != base {
		t.Errorf("machine-local accounts moved the fingerprint: %q -> %q", base, got)
	}
	if err := v.Put("cred:a", "two"); err != nil {
		t.Fatal(err)
	}
	if SyncFingerprint(path) == base {
		t.Error("a changed secret did not move the fingerprint")
	}
}
