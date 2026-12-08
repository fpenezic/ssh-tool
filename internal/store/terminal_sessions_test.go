package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func sessionNames(t *testing.T, db *DB, connID string) string {
	t.Helper()
	list, err := db.ListTerminalSessions(connID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range list {
		out = append(out, s.Name)
	}
	return strings.Join(out, ",")
}

func sessionFixture(t *testing.T) (*DB, string) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c, err := db.CreateConnection(NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return db, c.ID
}

func TestTerminalSessionCRUD(t *testing.T) {
	db, conn := sessionFixture(t)
	empty := db.ContentFingerprint()
	if strings.Contains(empty, "terminal_sessions") {
		t.Fatalf("an empty table must not be in the fingerprint: %s", empty)
	}
	build, err := db.CreateTerminalSession(conn, "  build ")
	if err != nil || build.Name != "build" {
		t.Fatalf("create: %+v %v", build, err)
	}
	logs, err := db.CreateTerminalSession(conn, "logs")
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, conn); got != "build,logs" {
		t.Fatalf("order %q", got)
	}
	if _, err := db.CreateTerminalSession(conn, "logs"); err != errTerminalSessionTaken {
		t.Fatalf("duplicate create: %v", err)
	}
	if _, err := db.RenameTerminalSession(build.ID, "logs"); err != errTerminalSessionTaken {
		t.Fatalf("duplicate rename: %v", err)
	}
	before := db.ContentFingerprint()
	if err := db.ReorderTerminalSessions(conn, []string{logs.ID, build.ID}); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, ""); got != "logs,build" {
		t.Fatalf("order after reorder %q", got)
	}
	if db.ContentFingerprint() == before {
		t.Error("reorder did not move the fingerprint")
	}
	if _, err := db.RenameTerminalSession(build.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteTerminalSession(logs.ID); err != nil {
		t.Fatal(err)
	}
	if got := sessionNames(t, db, conn); got != "claude" {
		t.Fatalf("after rename and delete %q", got)
	}
}

func TestValidTerminalSessionName(t *testing.T) {
	for _, ok := range []string{"a", "build-2", "x_Y", strings.Repeat("a", 40)} {
		if _, err := ValidTerminalSessionName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "  ", "a b", "a.b", "a:b", "a;reboot", "$(id)", "a'b", "a\nb", "č", strings.Repeat("a", 41)} {
		if _, err := ValidTerminalSessionName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTerminalSessionsGoWithTheirConnection(t *testing.T) {
	db, conn := sessionFixture(t)
	if _, err := db.CreateTerminalSession(conn, "build"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteConnection(conn); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM terminal_sessions`); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}

func TestMirrorTerminalSessions(t *testing.T) {
	src, conn := sessionFixture(t)
	if _, err := src.CreateTerminalSession(conn, "build"); err != nil {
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
	if got := sessionNames(t, dst, conn); got != "build" {
		t.Fatalf("sessions not mirrored: %q", got)
	}

	// An older app's snapshot has no such table: this machine keeps its
	// sessions, except those whose connection the pull removed.
	gone, err := dst.CreateConnection(NewConnection{Name: "gone", Hostname: "gone.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.CreateTerminalSession(gone.ID, "tmp"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.conn.Exec(`DROP TABLE terminal_sessions`); err != nil {
		t.Fatal(err)
	}
	old := vacuumCopy(t, src)
	for range 2 { // twice: the temporary table must not outlive a pull
		if err := dst.MirrorFrom(old); err != nil {
			t.Fatal(err)
		}
		if got := sessionNames(t, dst, ""); got != "build" {
			t.Fatalf("after an older snapshot: %q", got)
		}
	}
}

// An app from before the table can still carry it: after restoring a newer
// snapshot whole, its pulls empty it through the connection cascade, and it
// pushes the empty table with its own shadow nonce. That must not wipe this
// machine's rows; a push from an app that knows the table must still count.
func TestMirrorIgnoresSessionsFromAnOlderApp(t *testing.T) {
	f, _, _ := shadowFixture(t) // two session rows, one on a catalog connection
	dst, err := Open(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	snap := vacuumCopy(t, f.db)
	if err := ShadowSnapshot(snap, "n-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.MirrorFromWith(snap, ShadowTrust{FromSync: true, Nonce: "n-new"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM terminal_sessions`); n != 2 {
		t.Fatalf("a current push did not bring its sessions: %d", n)
	}

	// The older app's push: same file shape, table emptied, our mark left
	// stale, its own nonce in the shadow meta.
	old := vacuumCopy(t, f.db)
	if err := ShadowSnapshot(old, "n-restored"); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM terminal_sessions`, `DELETE FROM catalog_shadow_terminal_sessions`, `UPDATE catalog_shadow_meta SET nonce = 'n-older'`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	if _, err := dst.MirrorFromWith(old, ShadowTrust{FromSync: true, Nonce: "n-older"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM terminal_sessions`); n != 2 {
		t.Fatalf("an older app's empty table wiped this machine's sessions: %d left", n)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'catalog_shadow_sessions_meta'`); n != 0 {
		t.Fatal("the snapshot mark leaked into the live store")
	}
}

func TestTerminalSessionsSignatureError(t *testing.T) {
	db, conn := sessionFixture(t)
	if _, err := db.CreateTerminalSession(conn, "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.conn.Exec(`ALTER TABLE terminal_sessions RENAME TO ts_gone`); err != nil {
		t.Fatal(err)
	}
	if got := terminalSessionsSignature(db.conn); got != "terminal_sessions=error;" {
		t.Fatalf("a failed read gave %q", got)
	}
}

// A restart-time restore stages the snapshot file as it is when this
// machine holds no catalog data; local sessions the snapshot does not carry
// must survive it too, through the same merge the live pull uses.
func TestStagedRestoreKeepsSessions(t *testing.T) {
	db, conn := sessionFixture(t)
	if _, err := db.CreateTerminalSession(conn, "build"); err != nil {
		t.Fatal(err)
	}
	snap := vacuumCopy(t, db)
	raw, err := sql.Open("sqlite", snap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TABLE terminal_sessions`); err != nil { // an older app's file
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
		t.Fatal("staged the older file as it is: the sessions would be gone after the restart")
	}
	if n := rawCount(t, staged, `SELECT COUNT(*) FROM terminal_sessions`); n != 1 {
		t.Fatalf("staged store has %d sessions", n)
	}
}

// Deleting a local folder that holds a catalog root puts the root back at
// the top instead of failing on the catalog rows under it.
func TestDeleteFolderReleasesCatalogRoot(t *testing.T) {
	f := newCatalogFixture(t)
	parent, err := f.db.CreateFolder(NewFolder{Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	inner, _ := f.db.CreateFolder(NewFolder{Name: "inner", ParentID: &parent.ID})
	before := f.db.ContentFingerprint()
	if _, err := f.db.UpdateFolder(UpdateFolder{ID: f.cat.RootFolderID, ParentID: &inner.ID}); err != nil {
		t.Fatal(err)
	}
	if f.db.ContentFingerprint() == before {
		t.Error("moving a catalog root does not move the sync fingerprint")
	}
	if err := f.db.DeleteFolder(parent.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	root, err := f.db.GetFolder(f.cat.RootFolderID)
	if err != nil || root.ParentID != nil {
		t.Fatalf("root after delete: %+v %v", root, err)
	}
	if n := countWhere(t, f.db, `SELECT COUNT(*) FROM folders WHERE catalog_id IS NOT NULL`); n < 2 {
		t.Fatalf("catalog rows lost: %d", n)
	}
}
