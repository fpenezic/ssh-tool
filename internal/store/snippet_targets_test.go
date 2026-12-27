package store

import (
	"path/filepath"
	"testing"
)

func TestSnippetTargets(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	plain, err := db.CreateSnippet(SnippetInput{Name: "plain", Body: "uptime"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Targets != nil {
		t.Fatalf("a snippet without servers has %+v", plain.Targets)
	}
	base := db.ContentFingerprint()

	in := SnippetInput{Name: "plain", Body: "uptime", Targets: &SnippetTargets{
		Items: []SnippetTarget{{ConnectionID: "c1", Name: "web1"}, {FolderID: "f1", Name: "Shop"}}, TimeoutSeconds: 90,
	}}
	got, err := db.UpdateSnippet(plain.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Targets == nil || len(got.Targets.Items) != 2 || got.Targets.TimeoutSeconds != 90 {
		t.Fatalf("targets = %+v", got.Targets)
	}
	if db.ContentFingerprint() == base {
		t.Fatal("saved servers did not move the sync fingerprint")
	}
	list, err := db.ListSnippets(nil)
	if err != nil || len(list) != 1 || list[0].Targets == nil {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// An edit that says nothing about servers leaves them.
	if got, err = db.UpdateSnippet(plain.ID, SnippetInput{Name: "n", Body: "uptime"}); err != nil || got.Targets == nil {
		t.Fatalf("after a plain edit: %+v, %v", got, err)
	}
	// One without servers removes them.
	if got, err = db.UpdateSnippet(plain.ID, SnippetInput{Name: "n", Body: "uptime", Targets: &SnippetTargets{}}); err != nil || got.Targets != nil {
		t.Fatalf("after removing: %+v, %v", got, err)
	}
	// A server without an id is refused, and the edit with it.
	if _, err = db.UpdateSnippet(plain.ID, SnippetInput{Name: "bad", Body: "x", Targets: &SnippetTargets{Items: []SnippetTarget{{Name: "?"}}}}); err == nil {
		t.Fatal("a server without an id was stored")
	}
	if got, _ = db.GetSnippet(plain.ID); got.Name != "n" {
		t.Fatalf("a refused edit changed the snippet: %+v", got)
	}

	// Deleting the snippet takes its servers along.
	if _, err = db.UpdateSnippet(plain.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSnippet(plain.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := db.SettingsWithPrefix(snippetTargetsPrefix); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}
