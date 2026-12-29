package creds

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"ssh-tool/internal/store"
)

// A secret that could not be removed from the disk is not reported as
// removed: the rows naming it stay, and a retry finishes the job.
func TestFailedVaultDeleteIsReported(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not block the write here")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := newVaultAt(t, "master")
	s := &Service{DB: db, Vault: v}
	res, err := s.Create(CreateInput{Kind: "password", Name: "login", Password: "one"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Credential.ID
	if _, err := s.RotatePassword(id, "two"); err != nil {
		t.Fatal(err)
	}
	hist, err := s.ListSecretHistory(id)
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v, %d rows", err, len(hist))
	}

	// A pulled vault without any of these accounts.
	empty := filepath.Join(t.TempDir(), "pulled.enc")
	if _, err := InitVault(empty, "master"); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Dir(v.VaultPath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	mergeErr := v.MergeSnapshotVault(empty, "master", v.Accounts())
	histErr := s.DeleteSecretHistoryEntry(hist[0].ID)
	delErr := s.Delete(id)
	_ = os.Chmod(dir, 0o700)
	if mergeErr == nil {
		t.Error("the merge reported success")
	}
	if histErr == nil {
		t.Error("deleting a history entry reported success")
	}
	if delErr == nil {
		t.Error("deleting the credential reported success")
	}
	if h, _ := s.ListSecretHistory(id); len(h) != 1 {
		t.Errorf("history rows after the failure: %d", len(h))
	}
	if pw, err := s.RevealSecret(id); err != nil || pw != "two" {
		t.Errorf("credential after the failure: %q %v", pw, err)
	}

	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if left := v.AccountsWithPrefix("cred"); len(left) != 0 {
		t.Errorf("left in the vault: %v", left)
	}
}

// Deleting what is already gone succeeds, so a delete of several secrets
// that failed half way can be run again.
func TestDeleteAbsentAccountSucceeds(t *testing.T) {
	v := newVaultAt(t, "master")
	for i := 0; i < 2; i++ {
		if err := v.Delete("never:stored"); err != nil {
			t.Error(err)
		}
		if err := v.DeleteStored("never:stored"); err != nil {
			t.Error(err)
		}
	}
}
