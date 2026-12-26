package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// Taking a pulled vault over is no local change, but an edit made before it
// still is one.
func TestRestampSyncedVaultKeepsStoreEdits(t *testing.T) {
	dir := t.TempDir() // every platform's way to the data directory
	for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
		t.Setenv(k, dir)
	}
	db, err := store.Open(store.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := creds.NewVault()
	v.SetPath(creds.DefaultPath())
	if err := v.Init("p", false); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, vault: v}
	a.recordSyncPushedFingerprint()
	if err := v.Put("cred:x", "from the pull"); err != nil {
		t.Fatal(err)
	}
	if !a.syncDirty() {
		t.Fatal("the vault change is not seen")
	}
	rebaseSyncStampVault(a.syncPushedFingerprint(), "", creds.SyncFingerprint(creds.DefaultPath()))
	if a.syncDirty() {
		t.Error("the adopted vault counts as a local change")
	}
	if _, err := db.CreateConnection(store.NewConnection{Name: "n", Hostname: "h.example.com"}); err != nil {
		t.Fatal(err)
	}
	rebaseSyncStampVault(a.syncPushedFingerprint(), "", creds.SyncFingerprint(creds.DefaultPath()))
	if !a.syncDirty() {
		t.Error("the edit was taken for synced")
	}
	writeSyncStamp(syncRepushPrefix + "x")
	rebaseSyncStampVault(a.syncPushedFingerprint(), "", creds.SyncFingerprint(creds.DefaultPath()))
	if a.syncPushedFingerprint() != syncRepushPrefix+"x" {
		t.Error("a repush mark was lost")
	}
}

// A pending vault whose copy of this machine's secrets cannot be kept current
// is taken back, and its pull counts as not done.
func TestStaleOwnSecretsWithdrawTheStage(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
		t.Setenv(k, dir)
	}
	db, err := store.Open(store.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := creds.NewVault()
	v.SetPath(creds.DefaultPath())
	if err := v.Init("p", true); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, vault: v}
	if err := v.Put("keepass:x", "old"); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "s.stb")
	if err := backup.Create(snap, store.DefaultPath(), creds.DefaultPath(), "phrase", ""); err != nil {
		t.Fatal(err)
	}
	own, err := v.SealOwnAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if err := backup.StageVaultOnly(snap, "phrase", store.DefaultPath(), creds.DefaultPath(), backup.VaultStage{Own: own}); err != nil {
		t.Fatal(err)
	}
	_ = a.setSyncGeneration(7)
	v.OnOwnChange(a.refreshStagedOwn)
	if err := v.Put("keepass:x", "new"); err != nil {
		t.Fatal(err)
	}
	if !backup.PendingVaultOnly(store.DefaultPath()) || a.syncGeneration() != 7 {
		t.Fatal("a copy that could be refreshed took the stage back")
	}
	// A directory in its place: the copy cannot be written any more.
	waiting := filepath.Join(filepath.Dir(store.DefaultPath()), backup.PendingDir, "own.sealed")
	if err := os.Remove(waiting); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(waiting, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The transport switched since the pull: its own count is the one that
	// goes back, not the present one's.
	a.stagedTransport = "webdav"
	if err := db.SetSetting("sync_transport", "sftp"); err != nil {
		t.Fatal(err)
	}
	_ = a.setSyncGeneration(3)
	if err := v.Put("keepass:x", "newer"); err != nil {
		t.Fatal(err)
	}
	if a.syncGeneration() != 3 {
		t.Errorf("the other transport's generation moved to %d", a.syncGeneration())
	}
	if err := db.SetSetting("sync_transport", "webdav"); err != nil {
		t.Fatal(err)
	}
	if backup.PendingVaultOnly(store.DefaultPath()) || a.syncGeneration() != 6 {
		t.Errorf("still pending %v, generation %d", backup.PendingVaultOnly(store.DefaultPath()), a.syncGeneration())
	}
}

// Without auto-unlock nothing of this machine's own is written where it opens
// without a passphrase: the pulled vault waits, over a restart too, and goes in
// with the passphrase of an unlock when that fits.
func TestPulledVaultWaitsWithoutAutoUnlock(t *testing.T) {
	for _, newPass := range []string{"p", "another"} {
		t.Run(newPass, func(t *testing.T) {
			dir := t.TempDir()
			for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
				t.Setenv(k, dir)
			}
			db, err := store.Open(store.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			other := filepath.Join(t.TempDir(), "vault.enc")
			o, err := creds.InitVault(other, newPass)
			if err != nil {
				t.Fatal(err)
			}
			if err := o.Put("cred:x", "pulled"); err != nil {
				t.Fatal(err)
			}
			snap := filepath.Join(t.TempDir(), "s.stb")
			if err := backup.Create(snap, store.DefaultPath(), other, "phrase", ""); err != nil {
				t.Fatal(err)
			}
			v := creds.NewVault()
			v.SetPath(creds.DefaultPath())
			if err := v.Init("p", true); err != nil {
				t.Fatal(err)
			}
			if err := v.Put("keepass:x", "own"); err != nil {
				t.Fatal(err)
			}
			if err := v.Put(syncVaultPassphraseKey, "phrase"); err != nil {
				t.Fatal(err)
			}
			a := &App{db: db, vault: v}
			v.OnOwnChange(a.refreshStagedOwn)
			own, err := v.SealOwnAccounts()
			if err != nil || !v.MaySealOwn() {
				t.Fatal(err)
			}
			if err := backup.StageVaultOnly(snap, "phrase", store.DefaultPath(), creds.DefaultPath(), backup.VaultStage{Own: own, Was: creds.SharedFingerprint(creds.DefaultPath())}); err != nil {
				t.Fatal(err)
			}
			sealed := filepath.Join(filepath.Dir(store.DefaultPath()), backup.PendingDir, "own.sealed")
			if _, err := os.Stat(sealed); err != nil {
				t.Fatal(err)
			}
			a.lockVault(true) // auto-unlock is off from here on
			for _, p := range []string{sealed, creds.DefaultPath() + ".own"} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Errorf("%s is left: %v", p, err)
				}
			}
			if raw, err := os.ReadFile(filepath.Join(filepath.Dir(sealed), "WAITS")); err != nil || strings.Contains(string(raw), "sealed_passphrase") {
				t.Errorf("the sync passphrase is left: %s %v", raw, err)
			}
			// An older version looks for this one, and would not start with it.
			if _, err := os.Stat(filepath.Join(filepath.Dir(sealed), "READY")); !os.IsNotExist(err) {
				t.Errorf("READY is there: %v", err)
			}
			if done, err := backup.ApplyPending(store.DefaultPath(), creds.DefaultPath()); done || err != nil {
				t.Fatalf("the start applied it: %v %v", done, err)
			}
			if err := v.Unlock("p", false); err != nil || v.MaySealOwn() {
				t.Fatal(err)
			}
			if err := v.Put("keepass:x", "newer"); err != nil {
				t.Fatal(err)
			}
			// The snapshot's passphrase is the one of the pull.
			if err := v.Put(syncVaultPassphraseKey, "changed since"); err != nil {
				t.Fatal(err)
			}
			if err := v.Put("sync:onedrive_refresh_token", "renewed by itself"); err != nil {
				t.Fatal(err)
			}
			if p := a.SyncVaultPending(); p != (PendingVault{State: "waits"}) {
				t.Errorf("pending: %+v", p)
			}
			if newPass == "p" { // saved since the pull: not replaced without a question
				if err := v.Put("cred:later", "x"); err != nil {
					t.Fatal(err)
				}
				if p := a.SyncVaultPending(); !p.Changed {
					t.Errorf("pending after a save: %+v", p)
				}
				a.adoptWaitingVault("p")
				if _, ok, _ := v.Get("cred:later"); !ok || !backup.StagedVaultWaits(store.DefaultPath()) {
					t.Fatal("what was saved since is gone")
				}
				if err := v.DeleteStored("cred:later"); err != nil {
					t.Fatal(err)
				}
			}
			a.adoptWaitingVault("p")
			if newPass != "p" {
				if _, ok, _ := v.Get("cred:x"); ok || !backup.StagedVaultWaits(store.DefaultPath()) {
					t.Fatal("applied with a passphrase that does not fit")
				}
				if _, err := a.SyncAdoptVault(newPass); err != nil {
					t.Fatal(err)
				}
			}
			for k, want := range map[string]string{"cred:x": "pulled", "keepass:x": "newer", syncVaultPassphraseKey: "changed since", creds.StagedPhraseAccount: ""} {
				if got, _, _ := v.Get(k); got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
			if backup.PendingVaultOnly(store.DefaultPath()) {
				t.Error("still pending")
			}
			if _, err := os.Stat(sealed); !os.IsNotExist(err) {
				t.Error("a sealed copy was written")
			}
		})
	}
}
