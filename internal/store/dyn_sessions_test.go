package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// dynSessionFixture: an inventory folder with two hosts; returns the db, the
// folder id and the "dyn:<entry id>" key of host k1.
func dynSessionFixture(t *testing.T) (*DB, string, string) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f, err := db.CreateFolder(NewFolder{Name: "inv"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDynamicFolder(DynamicFolder{FolderID: f.ID, Provider: "ansible", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceDynamicEntries(f.ID, []DynamicEntry{
		{ID: "e1", ExternalID: "k1", Name: "web1", Hostname: "web1.example.com", Kind: "host"},
		{ID: "e2", ExternalID: "k2", Name: "web2", Hostname: "web2.example.com", Kind: "host"},
	}); err != nil {
		t.Fatal(err)
	}
	return db, f.ID, "dyn:e1"
}

func TestDynSessionsCRUD(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	a, err := db.CreateTerminalSession(key, "build")
	if err != nil {
		t.Fatal(err)
	}
	if a.ConnectionID != key {
		t.Fatalf("row key = %q", a.ConnectionID)
	}
	b, err := db.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "logs tail", Command: "journalctl -f"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTerminalSession(key, "build"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate name: %v", err)
	}
	// The other host has its own rows; saved connections see none of them.
	if _, err := db.CreateTerminalSession("dyn:e2", "build"); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, key); got != "build,logs tail" {
		t.Fatalf("list = %q", got)
	}
	if all, _ := db.ListTerminalSessions(""); len(all) != 0 {
		t.Fatalf("connection listing shows inventory rows: %d", len(all))
	}
	if listed, err := db.ListListedDynSessions(); err != nil || len(listed) != 3 || listed[0].ConnectionID != key {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	// Update, reorder, get, delete go through the same calls.
	if _, err := db.RenameTerminalSession(a.ID, "deploy"); err != nil {
		t.Fatal(err)
	}
	if err := db.ReorderTerminalSessions(key, []string{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, key); got != "logs tail,deploy" {
		t.Fatalf("after rename + reorder = %q", got)
	}
	got, err := db.GetTerminalSession(b.ID)
	if err != nil || got.Command != "journalctl -f" || got.ConnectionID != key {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if err := db.DeleteTerminalSession(b.ID); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, key); got != "deploy" {
		t.Fatalf("after delete = %q", got)
	}

	// A refresh that keeps the host keeps the rows, under its entry id.
	if err := db.ReplaceDynamicEntries(folder, []DynamicEntry{{ID: "e1", ExternalID: "k1", Name: "web1", Hostname: "web1-new.example.com", Kind: "host"}}); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, key); got != "deploy" {
		t.Fatalf("after refresh = %q", got)
	}
	// Pruning drops the rows of a host the provider no longer lists.
	if err := db.PruneDynamicEntryPrefs(folder, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_sessions WHERE external_id = 'k2'`); n != 0 {
		t.Fatalf("k2 rows survived the prune: %d", n)
	}
	// Gone with the folder.
	if err := db.DeleteFolder(folder); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 0 {
		t.Fatalf("%d rows outlived their folder", n)
	}
}

func TestDynSessionsHostNotListed(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	row, err := db.CreateTerminalSession(key, "build")
	if err != nil {
		t.Fatal(err)
	}
	// Not listed now (filtered, or not yet refreshed on this machine): the
	// row stays, but cannot be opened.
	if err := db.ReplaceDynamicEntries(folder, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetTerminalSession(row.ID); err == nil {
		t.Fatal("a row whose host is not listed was returned")
	}
	if _, err := db.CreateTerminalSession(key, "other"); err == nil {
		t.Fatal("created a row for a host that is not listed")
	}
	// Nor edited: there is no owner key to rename it under on the server.
	if _, err := db.RenameTerminalSession(row.ID, "renamed"); err == nil {
		t.Fatal("renamed a row whose host is not listed")
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_sessions WHERE name = 'build'`); n != 1 {
		t.Fatal("the refused rename was written")
	}
	// The rollback of a rename the server refused still lands, under the
	// owner key read before.
	back, err := db.UpdateTerminalSessionOwned(row.ID, TerminalSessionInput{Name: "back", Persistent: true}, key)
	if err != nil || back.Name != "back" || back.ConnectionID != key {
		t.Fatalf("owned update = %+v, %v", back, err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 1 {
		t.Fatalf("row dropped: %d", n)
	}
}

func TestDynSessionTmuxKey(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	k, err := db.TerminalSessionTmuxKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if k != DynSessionTmuxKey(folder, "k1") || len(k) != 8 || strings.ContainsAny(k, ":.") {
		t.Fatalf("key = %q", k)
	}
	if k2, _ := db.TerminalSessionTmuxKey("dyn:e2"); k2 == k {
		t.Fatal("two hosts share a tmux key")
	}
	if k3, _ := db.TerminalSessionTmuxKey("conn-123"); k3 != "conn-123" {
		t.Fatalf("connection key changed: %q", k3)
	}
}

func TestCopyDynSessionsToConnection(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	if _, err := db.CreateTerminalSession(key, "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "top", Command: "htop"}); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTerminalSession(c.ID, "build"); err != nil { // already there: skipped
		t.Fatal(err)
	}
	n, err := db.CopyDynSessionsToConnection(folder, "k1", c.ID)
	if err != nil || n != 1 {
		t.Fatalf("copied %d, %v", n, err)
	}
	if got := sessionNames(t, db, c.ID); got != "build,top" {
		t.Fatalf("connection rows = %q", got)
	}
}

func TestDynSessionsFingerprint(t *testing.T) {
	db, _, key := dynSessionFixture(t)
	before := db.ContentFingerprint()
	if strings.Contains(before, "dynsessions=") {
		t.Fatal("an empty table signs")
	}
	row, err := db.CreateTerminalSession(key, "build")
	if err != nil {
		t.Fatal(err)
	}
	fp1 := db.ContentFingerprint()
	if fp1 == before || FingerprintSegments(fp1)["dynsessions"] == "" {
		t.Fatalf("a new row did not change the fingerprint: %q", fp1)
	}
	if _, err := db.RenameTerminalSession(row.ID, "deploy"); err != nil {
		t.Fatal(err)
	}
	if fp2 := db.ContentFingerprint(); fp2 == fp1 {
		t.Fatal("a rename did not change the fingerprint")
	}
}

func TestMirrorDynSessions(t *testing.T) {
	src, folder, key := dynSessionFixture(t)
	if _, err := src.CreateTerminalSession(key, "build"); err != nil {
		t.Fatal(err)
	}
	dst, err := Open(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := dst.MirrorFrom(vacuumCopy(t, src)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions WHERE folder_id = ?`, folder); n != 1 {
		t.Fatalf("rows not mirrored: %d", n)
	}

	// An app from before the table: this machine keeps its rows.
	if _, err := src.conn.Exec(`DROP TABLE dynamic_entry_sessions`); err != nil {
		t.Fatal(err)
	}
	old := vacuumCopy(t, src)
	for range 2 {
		info, err := dst.MirrorFromWith(old, ShadowTrust{})
		if err != nil {
			t.Fatal(err)
		}
		if !info.KeptSessions {
			t.Fatal("kept rows not reported (the next sync would not push them back)")
		}
		if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 1 {
			t.Fatalf("after an older snapshot: %d rows", n)
		}
	}
}

// An app before migration 37 that restored a newer snapshot whole carries
// the table frozen, with the older app's shadow nonce: its push must not
// replace this machine's rows; a current push must.
func TestMirrorIgnoresDynSessionsFromAnOlderApp(t *testing.T) {
	src, _, key := dynSessionFixture(t)
	if _, err := src.CreateTerminalSession(key, "build"); err != nil {
		t.Fatal(err)
	}
	dst, err := Open(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	snap := vacuumCopy(t, src)
	if err := ShadowSnapshot(snap, "n-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.MirrorFromWith(snap, ShadowTrust{FromSync: true, Nonce: "n-new"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 1 {
		t.Fatalf("a current push did not bring its rows: %d", n)
	}

	old := vacuumCopy(t, src)
	if err := ShadowSnapshot(old, "n-restored"); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM dynamic_entry_sessions`, `UPDATE catalog_shadow_meta SET nonce = 'n-older'`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	if _, err := dst.MirrorFromWith(old, ShadowTrust{FromSync: true, Nonce: "n-older"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 1 {
		t.Fatalf("an older app's empty table wiped this machine's rows: %d left", n)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'catalog_shadow_dynsessions_meta'`); n != 0 {
		t.Fatal("the snapshot mark leaked into the live store")
	}
}

func TestStagedRestoreKeepsDynSessions(t *testing.T) {
	db, _, key := dynSessionFixture(t)
	if _, err := db.CreateTerminalSession(key, "build"); err != nil {
		t.Fatal(err)
	}
	snap := vacuumCopy(t, db)
	raw, err := sql.Open("sqlite", snap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TABLE dynamic_entry_sessions`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	staged, cleanup, err := db.PrepareStagedStore(snap, ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	if staged == snap {
		t.Fatal("staged the older file as it is: the rows would be gone after the restart")
	}
	if n := rawCount(t, staged, `SELECT COUNT(*) FROM dynamic_entry_sessions`); n != 1 {
		t.Fatalf("staged store has %d rows", n)
	}
}
