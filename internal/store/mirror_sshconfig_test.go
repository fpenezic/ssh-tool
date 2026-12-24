package store

import (
	"path/filepath"
	"testing"
)

// A pull leaves the hosts of this machine's ssh config alone, row ids
// included: open sessions are tied to them.
func TestMirrorKeepsSSHConfigHosts(t *testing.T) {
	dir := t.TempDir()
	open := func(name string) *DB {
		db, err := Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	mine, theirs := open("mine.db"), open("theirs.db")
	fill := func(db *DB, folder, provider, host string) {
		if _, err := db.conn.Exec(`INSERT OR IGNORE INTO folders (id, name, sort_order, settings_json, created_at, updated_at) VALUES (?, ?, 0, '{}', 1, 1)`, folder, folder); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(DynamicFolder{FolderID: folder, Provider: provider, Config: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		if err := db.ReplaceDynamicEntries(folder, []DynamicEntry{{ID: "row-" + host, FolderID: folder, ExternalID: host, Name: host}}); err != nil {
			t.Fatal(err)
		}
	}
	fill(mine, "ssh", "ssh_config", "lab1")
	fill(theirs, "ssh", "ssh_config", "other")
	// Another machine pinned a host this one lists too.
	fill(mine, "both", "ssh_config", "shared")
	fill(theirs, "both", "ssh_config", "x")
	c, err := theirs.CreateConnection(NewConnection{Name: "shared", Hostname: "shared.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := theirs.AddPinnedDynamicEntry(PinnedDynamicEntry{FolderID: "both", ExternalID: "shared", ConnectionID: c.ID}); err != nil {
		t.Fatal(err)
	}
	fill(mine, "pve", "proxmox", "old")
	fill(theirs, "pve", "proxmox", "new")
	fill(theirs, "fresh", "ssh_config", "theirs-only")
	if err := mine.MirrorFrom(filepath.Join(dir, "theirs.db")); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"ssh": "row-lab1", "pve": "row-new", "fresh": "", "both": ""} {
		es, err := mine.ListDynamicEntries(folder)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, e := range es {
			got += e.ID
		}
		if got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}

// They are not sent along either.
func TestSnapshotLeavesSSHConfigHostsOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for folder, provider := range map[string]string{"ssh": "ssh_config", "pve": "proxmox"} {
		if _, err := db.conn.Exec(`INSERT INTO folders (id, name, sort_order, settings_json, created_at, updated_at) VALUES (?, ?, 0, '{}', 1, 1)`, folder, folder); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(DynamicFolder{FolderID: folder, Provider: provider, Config: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		if err := db.ReplaceDynamicEntries(folder, []DynamicEntry{{ID: folder, FolderID: folder, ExternalID: "h", Name: "h"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ShadowSnapshot(path, "n"); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for folder, want := range map[string]int{"ssh": 0, "pve": 1} {
		if es, err := db.ListDynamicEntries(folder); err != nil || len(es) != want {
			t.Errorf("%s: %d hosts, %v", folder, len(es), err)
		}
	}
}

func TestRelinkHopsOnlyInJumpHosts(t *testing.T) {
	to := func(ref string) string {
		if ref == "dyn:f/a" {
			return "new"
		}
		return ""
	}
	in := `{"env_vars":{"connection_id":"dyn:f/a"},"jump_host":{"chain":{"connection_id":"dyn:f/a","via":{"connection_id":"dyn:f/b"}}}}`
	want := `{"env_vars":{"connection_id":"dyn:f/a"},"jump_host":{"chain":{"connection_id":"new","via":{"connection_id":"dyn:f/b"}}}}`
	if got, changed, err := relinkHops(in, to); err != nil || !changed || got != want {
		t.Errorf("%s, %v, %v", got, changed, err)
	}
	only := `{"env_vars":{"connection_id":"dyn:f/a"}}`
	if got, changed, err := relinkHops(only, to); err != nil || changed || got != only {
		t.Errorf("%s, %v, %v", got, changed, err)
	}
}
