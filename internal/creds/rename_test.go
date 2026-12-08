package creds

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.enc")
	tmp := path + ".tmp"
	_ = os.WriteFile(path, []byte("old"), 0o600)
	_ = os.WriteFile(tmp, []byte("new"), 0o600)
	if err := replaceFile(tmp, path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("content %q", b)
	}
	// A missing source fails at once, without the retries.
	if err := replaceFile(tmp, path); err == nil {
		t.Fatal("renaming a missing file succeeded")
	}
}
