package store

import (
	"path/filepath"
	"testing"
)

// ContentFingerprint is the sync change signal. It must move on a
// real mutation, stay put across reopen (same data), and NOT move on
// a VACUUM INTO snapshot (push runs one - the property whose absence
// caused an endless idle push loop).
func TestContentFingerprintTracksMutations(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	fp0 := db.ContentFingerprint()
	if _, err := db.ListConnections(nil); err != nil {
		t.Fatal(err)
	}
	if fp := db.ContentFingerprint(); fp != fp0 {
		t.Fatalf("read changed fingerprint: %q -> %q", fp0, fp)
	}
	c, err := db.CreateConnection(NewConnection{Name: "a", Hostname: "h"})
	if err != nil {
		t.Fatal(err)
	}
	fp1 := db.ContentFingerprint()
	if fp1 == fp0 {
		t.Fatalf("create did not change fingerprint: %q", fp1)
	}
	if err := db.DeleteConnection(c.ID); err != nil {
		t.Fatal(err)
	}
	if fp := db.ContentFingerprint(); fp == fp1 {
		t.Fatalf("delete did not change fingerprint: %q", fp)
	}
}

func TestContentFingerprintStableAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateConnection(NewConnection{Name: "a", Hostname: "h"}); err != nil {
		t.Fatal(err)
	}
	fp1 := db.ContentFingerprint()
	_ = db.Close()

	// Reopen: same data must yield the same fingerprint - the
	// per-connection data_version predecessor failed exactly here,
	// pushing on every launch.
	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if fp2 := db2.ContentFingerprint(); fp2 != fp1 {
		t.Fatalf("fingerprint changed across reopen: %q -> %q", fp1, fp2)
	}
}

func TestContentFingerprintStableAcrossVacuumInto(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateConnection(NewConnection{Name: "a", Hostname: "h"}); err != nil {
		t.Fatal(err)
	}
	before := db.ContentFingerprint()
	if _, err := db.Conn().Exec("VACUUM INTO ?", filepath.Join(dir, "snap.db")); err != nil {
		t.Fatal(err)
	}
	if after := db.ContentFingerprint(); after != before {
		t.Fatalf("VACUUM INTO changed fingerprint %q -> %q (would re-dirty + loop)", before, after)
	}
}

// The hosts of an inventory folder are a cache of what the provider says,
// not an edit of the profile. In a folder without a timer they change when
// the user refreshes it, and only a push takes them to another machine.
func TestContentFingerprintIgnoresInventoryHosts(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f, err := db.CreateFolder(NewFolder{Name: "inv"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(DynamicFolder{FolderID: f.ID, Provider: "proxmox", Config: map[string]any{}, RefreshSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	before := db.ContentFingerprint()
	for _, ids := range [][]string{{"1", "2"}, {"1"}, {}} {
		var es []DynamicEntry
		for _, id := range ids {
			es = append(es, DynamicEntry{ID: "e" + id, ExternalID: id, Name: id, Kind: "guest_vm"})
		}
		if err := db.ReplaceDynamicEntries(f.ID, es); err != nil {
			t.Fatal(err)
		}
		if got := db.ContentFingerprint(); got != before {
			t.Errorf("hosts %v look like an edit:\n%s\n%s", ids, before, got)
		}
	}
	if _, err := db.conn.Exec(`UPDATE dynamic_folders SET refresh_seconds = 0`); err != nil {
		t.Fatal(err)
	}
	before = db.ContentFingerprint()
	if err := db.ReplaceDynamicEntries(f.ID, []DynamicEntry{{ID: "e9", ExternalID: "9", Name: "9", Kind: "guest_vm"}}); err != nil {
		t.Fatal(err)
	}
	if db.ContentFingerprint() == before {
		t.Error("a list refreshed by hand does not reach other machines")
	}
}

// Every edit shows: also next to a row saved by a clock that runs ahead, and
// two in one second.
func TestContentFingerprintSeesEveryEdit(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ahead, err := db.CreateConnection(NewConnection{Name: "a", Hostname: "a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(NewConnection{Name: "b", Hostname: "b.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	f, err := db.CreateFolder(NewFolder{Name: "inv"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(DynamicFolder{FolderID: f.ID, Provider: "proxmox", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) func() {
		return func() {
			t.Helper()
			if _, err := db.conn.Exec(q, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	host := func(id, hostname, status string) func() {
		return func() {
			t.Helper()
			if err := db.ReplaceDynamicEntries(f.ID, []DynamicEntry{{ID: id, ExternalID: "vm", Name: "vm", Kind: "guest_vm", Hostname: hostname, Status: status}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	exec(`INSERT INTO images (id, md5, data, created_at) VALUES ('catimg-x', 'm', x'00', 1)`)()
	name := "changed"
	for _, s := range []struct {
		what  string
		do    func()
		moves bool
	}{
		{"a clock an hour ahead", exec(`UPDATE connections SET updated_at = updated_at + 3600 WHERE id = ?`, ahead.ID), false},
		{"a rename", func() {
			if _, err := db.UpdateConnection(UpdateConnection{ID: c.ID, Name: &name}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a note that is only a zero", exec(`UPDATE connections SET notes = '0' WHERE id = ?`, c.ID), true},
		{"opened", exec(`UPDATE connections SET last_used_at = 5 WHERE id = ?`, c.ID), false},
		{"an inventory host", host("1", "old.example.com", "running"), true},
		{"its address", host("2", "new.example.com", "running"), true},
		{"the same host refreshed", host("3", "new.example.com", "stopped"), false},
		{"an image from a catalog as its icon", exec(`UPDATE connections SET icon_image_id = 'catimg-x' WHERE id = ?`, c.ID), true},
		{"a column a migration adds", exec(`ALTER TABLE connections ADD COLUMN later INTEGER NOT NULL DEFAULT 0`), false},
		{"set in one row", exec(`UPDATE connections SET later = 1 WHERE id = ?`, c.ID), true},
	} {
		before := db.ContentFingerprint()
		s.do()
		if moved := db.ContentFingerprint() != before; moved != s.moves {
			t.Errorf("%s: moved %v, want %v", s.what, moved, s.moves)
		}
	}
}
