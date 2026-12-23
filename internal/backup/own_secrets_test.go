package backup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

func TestVaultSwapKeepsOwnSecrets(t *testing.T) {
	mk := func(pass string, secrets map[string]string) (dir, db, vault string) {
		dir = t.TempDir()
		db, vault = filepath.Join(dir, "store.db"), filepath.Join(dir, "vault.enc")
		s, err := store.Open(db)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		v, err := creds.InitVault(vault, pass)
		if err != nil {
			t.Fatal(err)
		}
		for k, x := range secrets {
			if err := v.Put(k, x); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	_, db1, v1 := mk("new pass", map[string]string{"cred:a": "from A", "keepass:x": "A's own", "keepass:only-a": "x", "sync:sftp_password": "A's"})
	snap := filepath.Join(t.TempDir(), "s.stb")
	if err := Create(snap, db1, v1, "sync phrase", ""); err != nil {
		t.Fatal(err)
	}
	_, db2, v2 := mk("old pass", map[string]string{"cred:b": "gone", "keepass:x": "B's own", "sync:passphrase": "sync phrase", "sync:sftp_key": "B's key"})
	b := creds.NewVault()
	b.SetPath(v2)
	if err := b.Unlock("old pass", true); err != nil {
		t.Fatal(err)
	}
	own, err := b.SealOwnAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if err := StageVaultOnly(snap, "sync phrase", db2, v2, own); err != nil {
		t.Fatal(err)
	}
	b.Lock(false)
	want := func(v *creds.Vault) {
		t.Helper()
		for k, x := range map[string]string{"cred:a": "from A", "cred:b": "", "keepass:x": "B's own", "keepass:only-a": "", "sync:passphrase": "sync phrase", "sync:sftp_key": "B's key", "sync:sftp_password": ""} {
			if got, _, err := v.Get(k); got != x || err != nil {
				t.Errorf("%s = %q %v, want %q", k, got, err, x)
			}
		}
	}

	// Without the restart: the waiting vault opens with the new passphrase.
	staged, err := StagedVault(db2)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(staged)
	copyOf := filepath.Join(t.TempDir(), "vault.enc")
	raw, _ := os.ReadFile(v2)
	if err := os.WriteFile(copyOf, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	live := creds.NewVault()
	live.SetPath(copyOf)
	if err := live.Unlock("old pass", true); err != nil {
		t.Fatal(err)
	}
	if err := live.AdoptSnapshotVault(staged, "typo"); !errors.Is(err, creds.ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if got, _, _ := live.Get("cred:b"); got != "gone" {
		t.Error("a wrong passphrase changed the vault")
	}
	if err := live.AdoptSnapshotVault(staged, "new pass"); err != nil {
		t.Fatal(err)
	}
	want(live)
	live.Lock(false)
	if live.Unlock("old pass", false) == nil {
		t.Error("the old passphrase still opens it")
	}
	if ok, err := live.AutoUnlock(); !ok || err != nil {
		t.Errorf("auto-unlock with the new passphrase: %v %v", ok, err)
	}
	want(live)

	// With it.
	if ok, err := ApplyPending(db2, v2); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(db2), PendingDir)); !os.IsNotExist(err) {
		t.Errorf("the pending directory is left: %v", err)
	}
	after := creds.NewVault()
	after.SetPath(v2)
	if err := after.Unlock("new pass", false); err != nil {
		t.Fatal(err)
	}
	want(after)
	if _, err := os.Stat(v2 + ".own"); !os.IsNotExist(err) {
		t.Errorf("the own secrets still wait: %v", err)
	}
	if _, err := StagedVault(db2); !errors.Is(err, ErrNoStagedVault) {
		t.Errorf("staged vault after the swap: %v", err)
	}
}
