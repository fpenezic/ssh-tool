package store

import (
	"path/filepath"
	"sort"
	"strings"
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

// Of two lists of the same folder with a timer the newer one stays, whatever
// the last refresh here said; a host on both sides keeps this machine's id.
func TestMirrorKeepsRefreshedHosts(t *testing.T) {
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
	fill := func(db *DB, folder, cfg string, every int, host string) {
		if _, err := db.conn.Exec(`INSERT INTO folders (id, name, sort_order, settings_json, created_at, updated_at) VALUES (?, ?, 0, '{}', 1, 1)`, folder, folder); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(DynamicFolder{FolderID: folder, Provider: "proxmox", Config: map[string]any{"url": cfg}, RefreshSeconds: every}); err != nil {
			t.Fatal(err)
		}
		if host == "" {
			return
		}
		if err := db.ReplaceDynamicEntries(folder, []DynamicEntry{{ID: "row-" + host, FolderID: folder, ExternalID: host, Name: host}}); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{}
	for _, c := range []struct {
		folder, cfgMine string
		every           int
		host, want      string
	}{
		{"timer", "a", 300, "mine", "row-mine"},
		{"by-hand", "a", 0, "mine2", "row-theirs-by-hand"},
		{"other-config", "b", 300, "mine3", "row-theirs-other-config"},
		{"never-listed", "a", 300, "", "row-theirs-never-listed"},
		{"failing", "a", 300, "mine4", "row-theirs-failing"},
		{"waiting", "a", 300, "mine5", "row-mine5"},
		{"older", "a", 300, "mine6", "row-theirs-older"},
		{"both", "a", 300, "theirs-both", "own-id"},
		{"edited", "b", 300, "mine7", "row-theirs-edited"},
		{"other-id", "b", 300, "theirs-other-id", "row-new-id"},
		{"same-host", "b", 300, "theirs-same-host", "own-id-2"},
		{"moved", "a", 300, "theirs-moved", "own-id-3"},
	} {
		fill(mine, c.folder, c.cfgMine, c.every, c.host)
		fill(theirs, c.folder, "a", c.every, "theirs-"+c.folder)
		want[c.folder] = c.want
	}
	if err := mine.SetDynamicFolderError("failing", "no route"); err != nil {
		t.Fatal(err)
	}
	if err := mine.SetDynamicFolderError("waiting", "no tunnel"); err != nil {
		t.Fatal(err)
	}
	// On the same settings now, but the list here is still of the old ones.
	if err := mine.UpdateDynamicFolder(DynamicFolder{FolderID: "edited", Provider: "proxmox", Config: map[string]any{"url": "a"}, RefreshSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		db *DB
		q  string
	}{
		{mine, `UPDATE dynamic_folders SET last_pulled_at = 200 WHERE last_pulled_at IS NOT NULL`},
		{mine, `UPDATE dynamic_folders SET last_pulled_at = 50 WHERE folder_id IN ('failing', 'older', 'both', 'moved')`},
		{mine, `UPDATE dynamic_entries SET id = 'own-id' WHERE folder_id = 'both'`},
		{mine, `UPDATE dynamic_entries SET id = 'own-id-2' WHERE folder_id = 'same-host'`},
		{mine, `UPDATE dynamic_entries SET id = 'own-id-3', hostname = 'before' WHERE folder_id = 'moved'`},
		{theirs, `UPDATE dynamic_folders SET last_pulled_at = 100`},
		{theirs, `UPDATE dynamic_entries SET id = 'row-new-id', hostname = 'elsewhere' WHERE folder_id = 'other-id'`},
	} {
		if _, err := x.db.conn.Exec(x.q); err != nil {
			t.Fatal(err)
		}
	}
	info, err := mine.MirrorFromWith(filepath.Join(dir, "theirs.db"), ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(info.PulledLists)
	if got := strings.Join(info.PulledLists, " "); got != "both edited failing moved never-listed older other-config other-id same-host" {
		t.Errorf("to refresh now: %s", got)
	}
	// The same snapshot once more brings nothing new.
	if info, err = mine.MirrorFromWith(filepath.Join(dir, "theirs.db"), ShadowTrust{}); err != nil || len(info.PulledLists) != 0 {
		t.Errorf("to refresh after the same pull again: %v, %v", info.PulledLists, err)
	}
	for folder, id := range want {
		es, err := mine.ListDynamicEntries(folder)
		if err != nil || len(es) != 1 || es[0].ID != id {
			t.Errorf("%s: %+v, %v, want %s", folder, es, err, id)
		}
		f, err := mine.GetDynamicFolder(folder)
		if err != nil || f == nil || f.LastPulledAt == nil {
			t.Fatalf("%s: %+v, %v", folder, f, err)
		}
		age := int64(100)
		if folder == "timer" || folder == "waiting" {
			age = 200
		}
		if (f.LastError != "") != (folder == "waiting" || folder == "failing") {
			t.Errorf("%s: error %q", folder, f.LastError)
		}
		if *f.LastPulledAt != age {
			t.Errorf("%s: listed at %d, want %d", folder, *f.LastPulledAt, age)
		}
	}
}

// A host unpinned on another machine is in the list again after the pull,
// once, whether or not this machine still has a row for it.
func TestMirrorListsUnpinnedHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "theirs.db")
	theirs, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer theirs.Close()
	mine, err := Open(filepath.Join(dir, "mine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mine.Close()
	host := func(id, x string) DynamicEntry { return DynamicEntry{ID: id, ExternalID: x, Name: x} }
	for db, es := range map[*DB][]DynamicEntry{
		mine:   {host("m-a", "a"), host("t-was-pinned", "p")}, // listed before it was pinned
		theirs: {host("t-a", "a"), host("t-was-pinned", "p"), host("t-old", "gone")},
	} {
		if _, err := db.conn.Exec(`INSERT INTO folders (id, name, sort_order, settings_json, created_at, updated_at) VALUES ('pve', 'pve', 0, '{}', 1, 1)`); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(DynamicFolder{FolderID: "pve", Provider: "proxmox", Config: map[string]any{}, RefreshSeconds: 300}); err != nil {
			t.Fatal(err)
		}
		if err := db.ReplaceDynamicEntries("pve", es); err != nil {
			t.Fatal(err)
		}
	}
	c, err := mine.CreateConnection(NewConnection{Name: "p", Hostname: "p.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mine.AddPinnedDynamicEntry(PinnedDynamicEntry{FolderID: "pve", ExternalID: "p", ConnectionID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if err := mine.MirrorFrom(path); err != nil {
		t.Fatal(err)
	}
	es, err := mine.ListDynamicEntries("pve")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range es {
		got[e.ID] = true
	}
	if len(got) != 2 || !got["m-a"] || !got["t-was-pinned"] {
		t.Errorf("listed %v", got)
	}
}
