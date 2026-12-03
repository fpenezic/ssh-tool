package store

import "testing"

func TestDynamicEntryPrefs(t *testing.T) {
	db := openTestDB(t)
	f, err := db.CreateFolder(NewFolder{Name: "nb"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k1"); err != nil || p != nil {
		t.Fatalf("empty = %+v, %v", p, err)
	}
	for _, p := range []DynamicEntryPref{
		{FolderID: f.ID, ExternalID: "k1", Username: "root"},
		{FolderID: f.ID, ExternalID: "k1", Username: "ubuntu", CredentialID: "c1"},
		{FolderID: f.ID, ExternalID: "k2", Username: "admin"},
	} {
		if err := db.SetDynamicEntryPref(p); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k1"); err != nil || p == nil || p.Username != "ubuntu" || p.CredentialID != "c1" {
		t.Fatalf("upsert = %+v", p)
	}
	// Pruning keeps listed hosts only.
	if err := db.PruneDynamicEntryPrefs(f.ID, []string{"k1", "k3"}); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k2"); err != nil || p != nil {
		t.Fatalf("k2 should be pruned: %+v", p)
	}
	// Both empty forgets.
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k1"}); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k1"); err != nil || p != nil {
		t.Fatalf("k1 should be forgotten: %+v", p)
	}
	// Gone with the folder.
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k9", Username: "x"}); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k9"); err != nil || p == nil {
		t.Fatalf("k9 seed = %+v, %v", p, err)
	}
	if err := db.DeleteFolder(f.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k9"); err != nil || p != nil {
		t.Fatalf("pref outlived its folder: %+v, %v", p, err)
	}
}

func TestSetDynamicEntryUsername(t *testing.T) {
	db := openTestDB(t)
	f, err := db.CreateFolder(NewFolder{Name: "nb"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k", CredentialID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDynamicEntryUsername(f.ID, "k", "root"); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k"); err != nil || p == nil || p.Username != "root" || p.CredentialID != "c1" {
		t.Fatalf("username write touched the credential: %+v, %v", p, err)
	}
	if err := db.SetDynamicEntryUsername(f.ID, "k", ""); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k"); err != nil || p == nil || p.CredentialID != "c1" || p.Username != "" {
		t.Fatalf("clearing the username must keep the credential row: %+v, %v", p, err)
	}
	if err := db.SetDynamicEntryUsername(f.ID, "new", ""); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "new"); err != nil || p != nil {
		t.Fatalf("an empty username creates nothing: %+v, %v", p, err)
	}
}

// Disabled rides the host's remembered-settings row: it outlives clearing
// the login, the login outlives enabling it, and a row with nothing left
// is dropped.
func TestSetDynamicEntryDisabled(t *testing.T) {
	db := openTestDB(t)
	f, err := db.CreateFolder(NewFolder{Name: "inv"})
	if err != nil {
		t.Fatal(err)
	}
	before := db.dynamicPrefsSignature()
	if err := db.SetDynamicEntryDisabled(f.ID, "k", true); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetDynamicEntryPref(f.ID, "k"); err != nil || p == nil || !p.Disabled {
		t.Fatalf("disable = %+v, %v", p, err)
	}
	if db.dynamicPrefsSignature() == before {
		t.Error("disabling a host did not change the sync signature")
	}
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k", Username: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDynamicEntryUsername(f.ID, "k", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.GetDynamicEntryPref(f.ID, "k"); p == nil || !p.Disabled {
		t.Fatalf("clearing the username dropped the disabled row: %+v", p)
	}
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k", CredentialID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDynamicEntryDisabled(f.ID, "k", false); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.GetDynamicEntryPref(f.ID, "k"); p == nil || p.Disabled || p.CredentialID != "c1" {
		t.Fatalf("enabling touched the credential: %+v", p)
	}
	if err := db.SetDynamicEntryPref(DynamicEntryPref{FolderID: f.ID, ExternalID: "k"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.GetDynamicEntryPref(f.ID, "k"); p != nil {
		t.Fatalf("empty, enabled row kept: %+v", p)
	}
	if db.dynamicPrefsSignature() != before {
		t.Error("signature of an empty table changed")
	}
}
