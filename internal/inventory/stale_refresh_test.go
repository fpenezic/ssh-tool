package inventory

import (
	"context"
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

// fetchHook is a provider whose Fetch runs a hook first (to change the
// folder mid-fetch) and returns a fixed list.
type fetchHook struct {
	hook    func()
	entries []Entry
}

func (fetchHook) Name() string { return "fake" }
func (p fetchHook) Fetch(context.Context, map[string]any) ([]Entry, error) {
	if p.hook != nil {
		p.hook()
	}
	return p.entries, nil
}

// A refresh whose folder configuration changes while it fetches (a sync
// pull adopting another provider setup, an edit) writes nothing: the old
// provider's list neither replaces the cache nor prunes the links,
// sessions and forwards of hosts it does not list.
func TestRefreshDropsAStaleResult(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "pve"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "fake", Config: map[string]any{"url": "https://old.example.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: "e1", FolderID: f.ID, ExternalID: "k1", Name: "web1", Hostname: "web1.example.com"}}); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(store.NewConnection{Name: "gw", Hostname: "gw.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LinkDynamicEntry(f.ID, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}

	m := NewManager(db, nil, nil)
	m.providers = map[string]Provider{"fake": fetchHook{
		hook: func() {
			if err := db.UpdateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "fake", Config: map[string]any{"url": "https://new.example.com"}}); err != nil {
				t.Error(err)
			}
		},
		entries: []Entry{{ExternalID: "k2", Name: "other", Hostname: "other.example.com"}},
	}}
	if err := m.Refresh(context.Background(), f.ID, true); err != nil {
		t.Fatal(err)
	}
	if id, _ := db.LinkedConnectionFor(f.ID, "k1"); id != c.ID {
		t.Fatalf("a stale refresh pruned the link: %q", id)
	}
	entries, _ := db.ListDynamicEntries(f.ID)
	if len(entries) != 1 || entries[0].ExternalID != "k1" {
		t.Fatalf("a stale refresh replaced the cache: %+v", entries)
	}

	// The next refresh, under the configuration now stored, applies.
	m.providers["fake"] = fetchHook{entries: []Entry{{ExternalID: "k2", Name: "other", Hostname: "other.example.com"}}}
	if err := m.Refresh(context.Background(), f.ID, true); err != nil {
		t.Fatal(err)
	}
	if entries, _ = db.ListDynamicEntries(f.ID); len(entries) != 1 || entries[0].ExternalID != "k2" {
		t.Fatalf("current refresh: %+v", entries)
	}
	if id, _ := db.LinkedConnectionFor(f.ID, "k1"); id != "" {
		t.Fatalf("a current refresh keeps the link of an unlisted host: %q", id)
	}
}
