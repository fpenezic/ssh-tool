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

// An address that the source could not say this time stays the one known, for
// the same host and under the same settings.
func TestRefreshKeepsAKnownAddress(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(store.NewFolder{Name: "pve"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "fake", Config: map[string]any{"n": "1"}}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(db, nil, nil)
	refresh := func(es ...Entry) string {
		t.Helper()
		m.providers = map[string]Provider{"fake": fetchHook{entries: es}}
		if err := m.Refresh(context.Background(), f.ID, true); err != nil {
			t.Fatal(err)
		}
		got, err := db.ListDynamicEntries(f.ID)
		if err != nil || len(got) != len(es) {
			t.Fatal(got, err)
		}
		return got[0].Hostname
	}
	known := Entry{ExternalID: "qemu:100", Name: "web", Hostname: "10.0.0.10"}
	silent := Entry{ExternalID: "qemu:100", Name: "web", Hostname: "web", AddressUnknown: true}
	for i, c := range []struct {
		e    Entry
		want string
	}{
		{silent, "web"}, // none known yet
		{known, "10.0.0.10"},
		{silent, "10.0.0.10"},
		{silent, "10.0.0.10"},
		{Entry{ExternalID: "qemu:100", Name: "web", Hostname: "web"}, "web"}, // it says it has none
		{known, "10.0.0.10"},
		{Entry{ExternalID: "qemu:100", Name: "db", Hostname: "db", AddressUnknown: true}, "db"}, // the id went to another one
		{known, "10.0.0.10"},
	} {
		if got := refresh(c.e); got != c.want {
			t.Errorf("step %d: %q, want %q", i, got, c.want)
		}
	}
	// The address went to another machine: a login must not follow it there.
	if got := refresh(silent, Entry{ExternalID: "qemu:101", Name: "other", Hostname: "10.0.0.10"}); got != "web" {
		t.Errorf("the address of another one: %q", got)
	}
	refresh(known)
	if err := db.UpdateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "fake", Config: map[string]any{"n": "2"}}); err != nil {
		t.Fatal(err)
	}
	if got := refresh(silent); got != "web" {
		t.Errorf("after the settings changed: %q", got)
	}
}
