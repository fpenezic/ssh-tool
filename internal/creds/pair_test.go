package creds

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

func newServiceAt(t *testing.T) (*Service, *store.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Service{DB: db, Vault: newVaultAt(t, "master")}, db
}

// onDisk reads an account the way the next start would.
func onDisk(t *testing.T, v *Vault, account string) (string, bool) {
	t.Helper()
	uv, err := UnlockVault(v.VaultPath(), "master")
	if err != nil {
		t.Fatal(err)
	}
	s, ok, err := uv.Get(account)
	if err != nil {
		t.Fatal(err)
	}
	return s, ok
}

// failFlush makes every vault write fail, as a full disk would.
func failFlush(t *testing.T, v *Vault) (restore func()) {
	t.Helper()
	tmp := v.VaultPath() + ".tmp"
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Remove(tmp) }
}

func TestReadThatStartedBeforeASaveIsNotKept(t *testing.T) {
	for name, change := range map[string]func(*Vault) error{
		"put":    func(v *Vault) error { return v.Put("a", "new") },
		"delete": func(v *Vault) error { return v.Delete("a") },
		"stored": func(v *Vault) error { return v.DeleteStored("a") },
	} {
		t.Run(name, func(t *testing.T) {
			v := newVaultAt(t, "master")
			if err := v.Put("a", "old"); err != nil {
				t.Fatal(err)
			}
			if err := v.Lock(false); err != nil {
				t.Fatal(err)
			}
			if err := v.Unlock("master", false); err != nil {
				t.Fatal(err)
			}
			_, ok, keep, err := v.readFile("a")
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if err := change(v); err != nil {
				t.Fatal(err)
			}
			keep()
			got, gotOK, _ := v.Get("a")
			want, wantOK := onDisk(t, v, "a")
			if got != want || gotOK != wantOK {
				t.Errorf("read %q %v, stored %q %v", got, gotOK, want, wantOK)
			}
		})
	}
}

func TestRotationKeepsThePreviousSecretOrFails(t *testing.T) {
	newID := "id-b"
	for _, c := range []struct {
		in     CreateInput
		rotate func(*Service, string) error
	}{
		{CreateInput{Kind: "password", Name: "p", Password: "old"}, func(s *Service, id string) error {
			_, err := s.RotatePassword(id, "new")
			return err
		}},
		{CreateInput{Kind: "api_token", Name: "t", APITokenID: "id-a", APITokenSecret: "old"}, func(s *Service, id string) error {
			_, err := s.RotateAPIToken(id, &newID, "new")
			return err
		}},
	} {
		t.Run(c.in.Kind, func(t *testing.T) {
			s, db := newServiceAt(t)
			res, err := s.Create(c.in)
			if err != nil {
				t.Fatal(err)
			}
			id, vk := res.Credential.ID, *res.Credential.VaultKey
			unchanged := func(when string) {
				t.Helper()
				if got, _ := onDisk(t, s.Vault, vk); got != "old" {
					t.Errorf("%s: the secret is %q", when, got)
				}
				now, err := db.GetCredential(id)
				if err != nil {
					t.Fatal(err)
				}
				if c.in.APITokenID != "" && now.Config["token_id"] != c.in.APITokenID {
					t.Errorf("%s: the id is %v next to the old secret", when, now.Config["token_id"])
				}
				if left := s.Vault.AccountsWithPrefix("credhist:"); len(left) != 0 {
					t.Errorf("%s: left behind: %v", when, left)
				}
			}
			if _, err := db.Conn().Exec(`CREATE TRIGGER no_history BEFORE INSERT ON credential_secret_history BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
				t.Fatal(err)
			}
			if c.rotate(s, id) == nil {
				t.Error("reported success without keeping the previous secret")
			}
			unchanged("no history")
			if _, err := db.Conn().Exec(`DROP TRIGGER no_history`); err != nil {
				t.Fatal(err)
			}
			restore := failFlush(t, s.Vault)
			if c.rotate(s, id) == nil {
				t.Error("reported success without a vault write")
			}
			restore()
			unchanged("no vault write")
			if c.in.APITokenID != "" {
				if _, err := db.Conn().Exec(`CREATE TRIGGER no_row BEFORE UPDATE ON credential_refs BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
					t.Fatal(err)
				}
				if c.rotate(s, id) == nil {
					t.Error("reported success without the row")
				}
				unchanged("no row")
				if _, err := db.Conn().Exec(`DROP TRIGGER no_row`); err != nil {
					t.Fatal(err)
				}
			}

			if err := c.rotate(s, id); err != nil {
				t.Fatal(err)
			}
			if got, _ := onDisk(t, s.Vault, vk); got != "new" {
				t.Errorf("after the rotation: %q", got)
			}
			h, err := s.ListSecretHistory(id)
			if err != nil || len(h) != 1 {
				t.Fatal(h, err)
			}
			if got, _ := onDisk(t, s.Vault, h[0].VaultAccount); got != "old" {
				t.Errorf("kept %q", got)
			}
		})
	}
}

func TestMergeTakesTheSourceAndLeavesWhatIsNew(t *testing.T) {
	src, v := newVaultAt(t, "master"), newVaultAt(t, "master")
	for _, a := range []string{"cred:both", "cred:remote", "catalog-token:c:m"} {
		if err := src.Put(a, "theirs"); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []string{"cred:both", "cred:gone", "catalog-token:c:m", "sync:passphrase"} {
		if err := v.Put(a, "mine"); err != nil {
			t.Fatal(err)
		}
	}
	had := v.Accounts()
	if err := v.Put("cred:new", "saved during the pull"); err != nil {
		t.Fatal(err)
	}
	restore := failFlush(t, v)
	if err := v.MergeSnapshotVault(src.VaultPath(), "master", had); err == nil {
		t.Error("a merge that could not be written succeeded")
	}
	restore()
	if got, _, _ := v.Get("cred:both"); got != "mine" {
		t.Errorf("half merged: %q", got)
	}
	if err := v.MergeSnapshotVault(src.VaultPath(), "master", had); err != nil {
		t.Fatal(err)
	}
	for acct, want := range map[string]string{
		"cred:both": "theirs", "cred:remote": "theirs", "cred:gone": "",
		"cred:new": "saved during the pull", "catalog-token:c:m": "mine", "sync:passphrase": "mine",
	} {
		if got, _ := onDisk(t, v, acct); got != want {
			t.Errorf("%s on disk: %q, want %q", acct, got, want)
		}
		if got, _, _ := v.Get(acct); got != want {
			t.Errorf("%s: %q, want %q", acct, got, want)
		}
	}
	// The same once more changes nothing, so nothing is there to push.
	before := SyncFingerprint(v.VaultPath())
	if err := v.MergeSnapshotVault(src.VaultPath(), "master", nil); err != nil {
		t.Fatal(err)
	}
	if SyncFingerprint(v.VaultPath()) != before {
		t.Error("an unchanged vault was sealed anew")
	}
}

func TestMergeIntoALockedVaultFails(t *testing.T) {
	src, v := newVaultAt(t, "master"), newVaultAt(t, "master")
	if err := v.Put("cred:gone", "x"); err != nil {
		t.Fatal(err)
	}
	had := v.Accounts()
	if err := v.Lock(false); err != nil {
		t.Fatal(err)
	}
	if err := v.MergeSnapshotVault(src.VaultPath(), "master", had); err == nil {
		t.Error("reported as merged while locked")
	}
}

func TestLockSaysWhenAutoUnlockStays(t *testing.T) {
	v := newVaultAt(t, "master")
	// A directory in its place cannot be removed or emptied.
	side := SidecarPath(v.VaultPath())
	if err := os.MkdirAll(filepath.Join(side, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := v.Lock(true); err == nil {
		t.Error("no word about the remembered passphrase")
	}
	if v.Status().Kind != StatusLocked {
		t.Error("not locked")
	}
}

func TestForgottenPassphraseGoesWhenItsFileCannot(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not block the removal here")
	}
	v := newVaultAt(t, "master")
	if err := WriteSidecar(v.VaultPath(), "master"); err != nil {
		t.Skipf("no sidecar here: %v", err)
	}
	dir := filepath.Dir(v.VaultPath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := v.Lock(true)
	_ = os.Chmod(dir, 0o700)
	if err != nil {
		t.Error(err)
	}
	if SidecarExists(v.VaultPath()) {
		t.Error("still remembered")
	}
	next := NewVault()
	next.SetPath(v.VaultPath())
	if ok, err := next.AutoUnlock(); ok || err != nil {
		t.Errorf("the next start: opened %v, %v", ok, err)
	}
}

func TestRotationForgetsARememberedPassphraseItCannotRenew(t *testing.T) {
	v := newVaultAt(t, "master")
	if err := WriteSidecar(v.VaultPath(), "master"); err != nil {
		t.Skipf("no sidecar here: %v", err)
	}
	if err := os.Mkdir(SidecarPath(v.VaultPath())+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	notRemembered, err := v.ChangePassphrase("master", "next")
	if err != nil {
		t.Fatal(err)
	}
	if notRemembered == nil {
		t.Error("no word about the remembered passphrase")
	}
	if raw, _ := os.ReadFile(SidecarPath(v.VaultPath()) + ".tmp"); len(raw) != 0 {
		t.Error("the new one was left behind")
	}
	if p, _ := ReadSidecar(v.VaultPath()); p != "" {
		t.Error("the old passphrase is still remembered")
	}
	if _, err := UnlockVault(v.VaultPath(), "next"); err != nil {
		t.Error(err)
	}
	if _, err := UnlockVault(v.VaultPath(), "master"); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("the old one: %v", err)
	}
}

func TestPairGuard(t *testing.T) {
	outer := EditPair()
	held := make(chan func(), 1)
	go func() { held <- HoldPair() }()
	time.Sleep(20 * time.Millisecond) // it waits by now
	inner := EditPair()               // and does not stop an edit inside one
	inner()
	inner() // twice counts once
	select {
	case <-held:
		t.Fatal("held while an edit runs")
	case <-time.After(20 * time.Millisecond):
	}
	outer()
	done := <-held
	edited := make(chan struct{})
	go func() { EditPair()(); close(edited) }()
	select {
	case <-edited:
		t.Fatal("an edit ran while the pair was held")
	case <-time.After(20 * time.Millisecond):
	}
	done()
	<-edited
}

// A credential is not created halfway into a backup's copy.
func TestCreateWaitsForTheHeldPair(t *testing.T) {
	s, db := newServiceAt(t)
	done := HoldPair()
	made := make(chan error, 1)
	go func() {
		_, err := s.Create(CreateInput{Kind: "password", Name: "p", Password: "x"})
		made <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if l, _ := db.ListCredentials(); len(l) != 0 {
		t.Error("the row is there already")
	}
	done()
	if err := <-made; err != nil {
		t.Fatal(err)
	}
}

// A damaged entry does not stop a pull that brings the account anew.
func TestMergeRepairsADamagedEntry(t *testing.T) {
	src, v := newVaultAt(t, "master"), newVaultAt(t, "master")
	if err := src.Put("cred:a", "theirs"); err != nil {
		t.Fatal(err)
	}
	v.file.file.Entries["cred:a"] = vaultItem{NonceB64: b64encode([]byte{1}), CTB64: b64encode([]byte("x"))}
	if _, _, err := v.Get("cred:a"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("reading it: %v", err)
	}
	if err := v.MergeSnapshotVault(src.VaultPath(), "master", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := onDisk(t, v, "cred:a"); got != "theirs" {
		t.Errorf("%q", got)
	}
}

// A sidecar that cannot take its place leaves no copy of the passphrase.
func TestUnplacedSidecarIsRemoved(t *testing.T) {
	v := newVaultAt(t, "master")
	side := SidecarPath(v.VaultPath())
	if err := os.MkdirAll(filepath.Join(side, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteSidecar(v.VaultPath(), "master"); err == nil {
		t.Error("reported as remembered")
	}
	if _, err := os.Stat(side + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("left behind: %v", err)
	}
	// One an earlier version left goes with the rest.
	if err := os.WriteFile(side+".tmp", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = DeleteSidecar(v.VaultPath())
	if _, err := os.Stat(side + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
}

// A credential that had no secret names none after a rotation that failed.
func TestFailedRotationLeavesNoName(t *testing.T) {
	s, db := newServiceAt(t)
	c, err := db.CreateCredential(store.NewCredential{Name: "t", Kind: store.CredAPIToken, StorageMode: store.StorageManaged, Config: map[string]any{"token_id": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`CREATE TRIGGER no_row BEFORE UPDATE OF config_json ON credential_refs BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	id := "b"
	if _, err := s.RotateAPIToken(c.ID, &id, "x"); err == nil {
		t.Fatal("reported success")
	}
	if now, err := db.GetCredential(c.ID); err != nil || now.VaultKey != nil || len(s.Vault.Accounts()) != 0 {
		t.Errorf("%+v %v, stored %v", now, err, s.Vault.Accounts())
	}
	// Locked before it could be taken back, it stays named.
	cred, err := db.GetCredential(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	undo, err := s.swapSecret(cred, "x", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Vault.Lock(false); err != nil {
		t.Fatal(err)
	}
	if err := undo(errors.New("no row")); err == nil {
		t.Error("no error")
	}
	if now, err := db.GetCredential(c.ID); err != nil || now.VaultKey == nil {
		t.Errorf("a stored secret nobody names: %+v %v", now, err)
	}
}
