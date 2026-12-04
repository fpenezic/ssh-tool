package creds

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A delete whose write fails keeps the entry, so a retry still writes it.
func TestDeleteKeepsEntryWhenFlushFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not block writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	v := newVaultAt(t, "correct horse")
	dir := filepath.Dir(v.VaultPath())
	if err := v.Put("dyn_pass:f:x", "s3cret"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	failed := v.DeleteStored("dyn_pass:f:x") != nil
	_ = os.Chmod(dir, 0o700)
	if !failed {
		t.Skip("the write did not fail here")
	}
	if got := v.HasStored("dyn_pass:f:x"); got != "yes" {
		t.Fatalf("after a failed delete: %q, want yes", got)
	}
	if err := v.DeleteStored("dyn_pass:f:x"); err != nil {
		t.Fatal(err)
	}
	if got := v.HasStored("dyn_pass:f:x"); got != "no" {
		t.Fatalf("after the retry: %q, want no", got)
	}
}
