package store

import (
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
