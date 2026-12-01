package main

import (
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

func TestApplyDynamicEntryPref(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db}
	f, _ := db.CreateFolder(store.NewFolder{Name: "nb"})
	e := &store.DynamicEntry{FolderID: f.ID, ExternalID: "k1"}
	c := store.Connection{}
	a.applyDynamicEntryPref(&c, e)
	if c.Overrides.Username != nil || c.Overrides.AuthRef != nil {
		t.Fatal("nothing remembered should change nothing")
	}
	// A deleted credential is skipped; the username applies.
	_ = db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: f.ID, ExternalID: "k1", Username: "root", CredentialID: "gone"})
	a.applyDynamicEntryPref(&c, e)
	if c.Overrides.Username == nil || *c.Overrides.Username != "root" || c.Overrides.AuthRef != nil {
		t.Fatalf("overrides = %+v", c.Overrides)
	}
	// The prompt's remember is stored after a success and keeps the
	// remembered credential.
	end := beginDynPrompt("100.90.1.7", &store.DynamicEntry{FolderID: f.ID, ExternalID: "k1", Name: "web"})
	ref := dynPromptFor("100.90.1.7")
	if ref == nil || ref.name != "web" {
		t.Fatalf("prompt ref = %+v", ref)
	}
	rememberDynPrompt(ref, "admin")
	if got := end(); got != "admin" {
		t.Fatalf("end = %q", got)
	}
	if dynPromptFor("100.90.1.7") != nil {
		t.Fatal("ref should be gone after the connect")
	}
	a.storeRememberedUser(e, "admin")
	if p, _ := db.GetDynamicEntryPref(f.ID, "k1"); p == nil || p.Username != "admin" || p.CredentialID != "gone" {
		t.Fatalf("stored = %+v", p)
	}
}

// Two dynamic connects to one address at once: the prompt cannot tell
// whose it is, so it offers nothing to remember until one ends.
func TestDynPromptCollision(t *testing.T) {
	endA := beginDynPrompt("192.0.2.9", &store.DynamicEntry{ExternalID: "a", Name: "a"})
	endB := beginDynPrompt("192.0.2.9", &store.DynamicEntry{ExternalID: "b", Name: "b"})
	if dynPromptFor("192.0.2.9") != nil {
		t.Fatal("ambiguous host should offer no remember")
	}
	endA()
	if r := dynPromptFor("192.0.2.9"); r == nil || r.name != "b" {
		t.Fatalf("after A ends = %+v", r)
	}
	endB()
	if dynPromptFor("192.0.2.9") != nil {
		t.Fatal("registry should be empty")
	}
}
