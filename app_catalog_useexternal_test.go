package main

import (
	"database/sql"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

// A user's own binding of a slot the catalog later backs with a
// Bitwarden / Vaultwarden item is reported as an override, and "use the
// catalog's item" never drops it while no registered server can read the
// item.
func TestCatalogUseExternalKeepsBindingUntilReadable(t *testing.T) {
	ca := newCatalogApp(t)
	a := ca.a
	cred, err := a.db.CreateCredential(store.NewCredential{Name: "my key", Kind: store.CredAgent})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CatalogBind(ca.cat.ID, "s1", cred.ID); err != nil {
		t.Fatal(err)
	}
	slots, _ := a.CatalogSlots(ca.cat.ID)
	if slots[0].OverridesExternal {
		t.Fatal("a plain slot is not an override")
	}
	// The admin moves the placeholder to a Vaultwarden item.
	if err := a.db.WithCatalogWriter(func(tx *sql.Tx) error {
		return a.db.UpsertCatalogSlotTx(tx, store.CatalogSlot{CatalogID: ca.cat.ID, UUID: "s1", Rev: 2, Type: "cred", Name: "admin",
			Kind: "external", Backend: "bitwarden", ExternalRefJSON: `{"cipher_id":"c-1","field":"password"}`})
	}); err != nil {
		t.Fatal(err)
	}
	slots, _ = a.CatalogSlots(ca.cat.ID)
	if s := slots[0]; s.State != "bound" || !s.OverridesExternal || s.VaultServers != 0 {
		t.Fatalf("override not reported: %+v", s)
	}
	if err := a.CatalogUseExternal(ca.cat.ID, "s1"); err == nil || !strings.Contains(err.Error(), "stays bound") {
		t.Fatalf("no server: %v", err)
	}
	if _, err := a.db.CreateBitwardenServer(store.BitwardenServer{Name: "team", ServerURL: "https://vault.example.com"}); err != nil {
		t.Fatal(err)
	}
	slots, _ = a.CatalogSlots(ca.cat.ID)
	if slots[0].VaultServers != 1 {
		t.Fatalf("servers: %+v", slots[0])
	}
	// The server cannot be asked here (no client): the binding stays.
	if err := a.CatalogUseExternal(ca.cat.ID, "s1"); err == nil || !strings.Contains(err.Error(), "stays bound") {
		t.Fatalf("unreadable item: %v", err)
	}
	if f, _ := a.db.GetFolder(ca.folderID); f.Settings.AuthRef == nil || *f.Settings.AuthRef != cred.ID {
		t.Fatalf("binding lost: %v", f.Settings.AuthRef)
	}
}

// The record's own placeholder comes from its catalog chain: inherited
// from the folder here.
func TestCatalogRecordAuthSlot(t *testing.T) {
	ca := newCatalogApp(t)
	info, err := ca.a.CatalogRecord("connections", ca.connID)
	if err != nil || info.AuthSlot != "s1" {
		t.Fatalf("connection: %+v %v", info, err)
	}
	if info, err = ca.a.CatalogRecord("folders", ca.folderID); err != nil || info.AuthSlot != "s1" {
		t.Fatalf("folder: %+v %v", info, err)
	}
}

// A credential set in the user's own layer is theirs, not the
// placeholder's: no slot to switch for that record.
func TestCatalogRecordAuthSlotOwnLayer(t *testing.T) {
	ca := newCatalogApp(t)
	if err := ca.a.db.SetCatalogOverride(ca.cat.ID, "c-uuid", "connections", `{"auth_ref":"local-cred"}`); err != nil {
		t.Fatal(err)
	}
	info, err := ca.a.CatalogRecord("connections", ca.connID)
	if err != nil || info.AuthSlot != "" {
		t.Fatalf("own layer: %+v %v", info, err)
	}
	if info, err = ca.a.CatalogRecord("folders", ca.folderID); err != nil || info.AuthSlot != "s1" {
		t.Fatalf("folder keeps the slot: %+v %v", info, err)
	}
}

// Conditional binding writes leave a binding made meanwhile alone.
func TestCatalogBindingConditionalWrites(t *testing.T) {
	ca := newCatalogApp(t)
	db, cat := ca.a.db, ca.cat.ID
	if err := db.SetCatalogBinding(cat, "s1", "cred", "new"); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.DeleteCatalogBindingIf(cat, "s1", "old"); err != nil || ok {
		t.Fatalf("delete of a changed binding: %v %v", ok, err)
	}
	if ok, err := db.SetCatalogBindingIfAbsent(cat, "s1", "cred", "old"); err != nil || ok {
		t.Fatalf("restore over a newer binding: %v %v", ok, err)
	}
	if ok, err := db.DeleteCatalogBindingIf(cat, "s1", "new"); err != nil || !ok {
		t.Fatalf("delete of the read binding: %v %v", ok, err)
	}
	if ok, err := db.SetCatalogBindingIfAbsent(cat, "s1", "cred", "old"); err != nil || !ok {
		t.Fatalf("restore into a free slot: %v %v", ok, err)
	}
}
