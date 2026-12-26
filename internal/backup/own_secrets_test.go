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
	if err := StageVaultOnly(snap, "sync phrase", db2, v2, VaultStage{Own: own}); err != nil {
		t.Fatal(err)
	}
	// A change after the stage reaches the waiting copy.
	b.OnOwnChange(func() {
		o, err := b.SealOwnAccounts()
		if err == nil {
			err = UpdateStagedOwn(db2, o)
		}
		if err != nil {
			t.Error(err)
		}
	})
	if err := b.Put("keepass:x", "B's newer"); err != nil {
		t.Fatal(err)
	}
	b.Lock(false)
	want := func(v *creds.Vault) {
		t.Helper()
		for k, x := range map[string]string{"cred:a": "from A", "cred:b": "", "keepass:x": "B's newer", "keepass:only-a": "", "sync:passphrase": "sync phrase", "sync:sftp_key": "B's key", "sync:sftp_password": ""} {
			if got, _, err := v.Get(k); got != x || err != nil {
				t.Errorf("%s = %q %v, want %q", k, got, err, x)
			}
		}
	}

	// Without the restart: the waiting vault opens with the new passphrase.
	staged, err := StagedVault(db2, "")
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
	if _, err := live.AdoptSnapshotVault(staged, "typo", ""); !errors.Is(err, creds.ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if got, _, _ := live.Get("cred:b"); got != "gone" {
		t.Error("a wrong passphrase changed the vault")
	}
	if _, err := live.AdoptSnapshotVault(staged, "new pass", "saved since"); !errors.Is(err, creds.ErrVaultChanged) {
		t.Fatalf("a vault that is another by now: %v", err)
	}
	if got, _, _ := live.Get("cred:b"); got != "gone" {
		t.Error("it was replaced all the same")
	}
	fp, err := live.AdoptSnapshotVault(staged, "new pass", creds.SharedFingerprint(copyOf))
	if err != nil || fp != creds.SyncFingerprint(copyOf) {
		t.Fatalf("adopt: %q %v", fp, err)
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
	if _, err := StagedVault(db2, ""); !errors.Is(err, ErrNoStagedVault) {
		t.Errorf("staged vault after the swap: %v", err)
	}
}

// Own secrets whose import failed at the unlock go in before a later write, so
// they cannot come back over it.
func TestWaitingOwnSecretsDoNotOverwriteLaterOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	v := creds.NewVault()
	v.SetPath(path)
	if err := v.Init("p", false); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"keepass:a", "keepass:b"} {
		if err := v.Put(k, "waiting"); err != nil {
			t.Fatal(err)
		}
	}
	own, err := v.SealOwnAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Put("keepass:a", "cached"); err != nil {
		t.Fatal(err)
	}
	if err := creds.InstallOwnAccounts(path, own); err != nil { // as if still there after an unlock
		t.Fatal(err)
	}
	if err := v.Put("keepass:b", "newer"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := v.Get("keepass:a"); got != "waiting" {
		t.Errorf("keepass:a = %q from the cache, want the settled one", got)
	}
	if err := v.Put("keepass:a", "new"); err != nil {
		t.Fatal(err)
	}
	v.Lock(false)
	if err := v.Unlock("p", false); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"keepass:a": "new", "keepass:b": "newer"} {
		if got, _, _ := v.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	// One nobody can read does not lock the user out.
	if err := creds.InstallOwnAccounts(path, []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	v.Lock(false)
	if err := v.Unlock("p", false); err != nil || creds.OwnAccountsWaiting(path) {
		t.Errorf("unreadable waiting secrets: %v, still there %v", err, creds.OwnAccountsWaiting(path))
	}
	if _, ok, _ := v.Get("keepass:a"); ok {
		t.Error("machine-local secrets of a swapped vault were kept without ours")
	}
}

// While the own secrets wait, the vault still holds the other machine's: a read
// gets ours, a removal is final, and the change signal hears of the import.
func TestWaitingOwnSecretsReadAndRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	v := creds.NewVault()
	v.SetPath(path)
	var moves [][2]string
	v.OnOwnTaken(func(before, after string) { moves = append(moves, [2]string{before, after}) })
	if err := v.Init("p", false); err != nil {
		t.Fatal(err)
	}
	put := func(k, x string) {
		t.Helper()
		if err := v.Put(k, x); err != nil {
			t.Fatal(err)
		}
	}
	put("sync:sftp_key", "ours")
	put("sync:onedrive_refresh_token", "ours too")
	own, err := v.SealOwnAccounts()
	if err != nil {
		t.Fatal(err)
	}
	put("sync:sftp_key", "theirs")
	put("sync:sftp_password", "theirs")
	if err := creds.InstallOwnAccounts(path, own); err != nil {
		t.Fatal(err)
	}
	if got := v.HasStored("sync:sftp_password"); got != "unknown" {
		t.Errorf("has stored: %s", got)
	}
	before := creds.SyncFingerprint(path)
	if got, _, _ := v.Get("sync:sftp_key"); got != "ours" {
		t.Errorf("read %q", got)
	}
	if _, ok, _ := v.Get("sync:sftp_password"); ok {
		t.Error("the other machine's password is readable")
	}
	if len(moves) != 1 || moves[0] != [2]string{before, creds.SyncFingerprint(path)} {
		t.Errorf("change signal: %v", moves)
	}
	told := 0
	v.OnOwnChange(func() { told++ })
	if err := v.DeleteStored("sync:onedrive_refresh_token"); err != nil || told != 1 {
		t.Errorf("removal: %v, told %d times", err, told)
	}
}
