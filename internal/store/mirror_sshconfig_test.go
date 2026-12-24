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
	fill(mine, "pve", "proxmox", "old")
	fill(theirs, "pve", "proxmox", "new")
	fill(theirs, "fresh", "ssh_config", "theirs-only")
	if err := mine.MirrorFrom(filepath.Join(dir, "theirs.db")); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"ssh": "row-lab1", "pve": "row-new", "fresh": ""} {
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
