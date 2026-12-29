package main

import (
	"errors"
	"os"
	"path/filepath"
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
	if err := backup.StageVaultOnly(snap, "phrase", "phrase", store.DefaultPath(), creds.DefaultPath(), own); err != nil {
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

// Without auto-unlock no copy of this machine's own secrets is made for a
// restart. The pulled vault is applied with its passphrase, and only then the
// pull is done.
func TestPulledVaultWithoutAutoUnlock(t *testing.T) {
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
	o, err := creds.InitVault(other, "another")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Put("cred:x", "pulled"); err != nil {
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
	a := &App{db: db, vault: v}
	v.OnOwnChange(a.refreshStagedOwn)

	// Staged with auto-unlock on: taken back with it, copy and all.
	snap := filepath.Join(t.TempDir(), "s.stb")
	if err := backup.Create(snap, store.DefaultPath(), other, "phrase", ""); err != nil {
		t.Fatal(err)
	}
	own, err := v.SealOwnAccounts()
	if err != nil || !v.MaySealOwn() {
		t.Fatal(err)
	}
	if err := backup.StageVaultOnly(snap, "phrase", "phrase", store.DefaultPath(), creds.DefaultPath(), own); err != nil {
		t.Fatal(err)
	}
	a.stagedTransport = "webdav"
	_ = a.setSyncGenerationFor("webdav", 7)
	a.lockVault(true)
	pending := filepath.Join(filepath.Dir(store.DefaultPath()), backup.PendingDir)
	if left, _ := os.ReadDir(pending); len(left) > 0 || a.syncGenerationFor("webdav") != 6 {
		t.Errorf("after auto-unlock went: %v, generation %d", left, a.syncGenerationFor("webdav"))
	}
	if err := v.Unlock("p", false); err != nil || v.MaySealOwn() {
		t.Fatal(err)
	}

	// One that a stage left which failed halfway goes with auto-unlock as well.
	if err := os.MkdirAll(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pending, "own.sealed"), own, 0o600); err != nil {
		t.Fatal(err)
	}
	a.lockVault(true)
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Errorf("a copy is left: %v", err)
	}
	if err := v.Unlock("p", false); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	a.pulledVault = &pulledVault{raw: raw, transport: "webdav", generation: 7}
	if _, err := a.SyncAdoptVault("typo"); !errors.Is(err, creds.ErrWrongPassphrase) || a.syncGenerationFor("webdav") != 6 {
		t.Fatalf("a wrong passphrase: %v, generation %d", err, a.syncGenerationFor("webdav"))
	}
	if warning, err := a.SyncAdoptVault("another"); err != nil || warning != "" {
		t.Fatal(warning, err)
	}
	for k, want := range map[string]string{"cred:x": "pulled", "keepass:x": "own"} {
		if got, _, _ := v.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if a.syncGenerationFor("webdav") != 7 || a.pulledVault != nil {
		t.Errorf("the pull is not done: generation %d", a.syncGenerationFor("webdav"))
	}
}
