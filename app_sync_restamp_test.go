package main

import (
	"testing"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// Taking a pulled vault over is no local change, but an edit made before it
// still is one.
func TestRestampSyncedVaultKeepsStoreEdits(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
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
	a.rebaseSyncVaultSegment()
	if a.syncDirty() {
		t.Error("the adopted vault counts as a local change")
	}
	if _, err := db.CreateConnection(store.NewConnection{Name: "n", Hostname: "h.example.com"}); err != nil {
		t.Fatal(err)
	}
	a.rebaseSyncVaultSegment()
	if !a.syncDirty() {
		t.Error("the edit was taken for synced")
	}
	writeSyncStamp(syncRepushPrefix + "x")
	a.rebaseSyncVaultSegment()
	if a.syncPushedFingerprint() != syncRepushPrefix+"x" {
		t.Error("a repush mark was lost")
	}
}
