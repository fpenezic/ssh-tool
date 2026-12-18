package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// A row's icon round-trips in both tables, survives a rename and a pin, is
// cleared with its name, and signs into the fingerprint only when set.
func TestSessionRowIcon(t *testing.T) {
	db, conn := sessionFixture(t)
	r, err := db.CreateTerminalSessionWith(conn, TerminalSessionInput{Name: "build", Persistent: true})
	if err != nil {
		t.Fatal(err)
	}
	plain := db.ContentFingerprint()
	in := r.Input(r.Name)
	in.IconName, in.IconColor = "bot", "teal"
	r, err = db.UpdateTerminalSession(r.ID, in)
	if err != nil || r.IconName != "bot" || r.IconColor != "teal" {
		t.Fatalf("update: %+v %v", r, err)
	}
	if db.ContentFingerprint() == plain {
		t.Fatal("an icon change must change the fingerprint")
	}
	if r, err = db.RenameTerminalSession(r.ID, "build2"); err != nil || r.IconName != "bot" {
		t.Fatalf("rename lost the icon: %+v %v", r, err)
	}
	in = r.Input(r.Name)
	in.IconName = ""
	if r, err = db.UpdateTerminalSession(r.ID, in); err != nil || r.IconColor != "" {
		t.Fatalf("no icon keeps no colour: %+v %v", r, err)
	}

	db2, folder, key := dynSessionFixture(t)
	d, err := db2.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "claude", Persistent: true, IconName: "bot", IconColor: "mauve"})
	if err != nil || d.IconName != "bot" || d.IconColor != "mauve" {
		t.Fatalf("dyn create: %+v %v", d, err)
	}
	c, err := db2.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db2.CopyDynSessionsToConnection(folder, "k1", c.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := db2.ListTerminalSessions(c.ID)
	if err != nil || len(rows) != 1 || rows[0].IconName != "bot" || rows[0].IconColor != "mauve" {
		t.Fatalf("pin lost the icon: %+v %v", rows, err)
	}
}

// An uploaded image on a row: replaces the built-in icon, signs into the
// fingerprint, counts as a use, carries over a pin, and deleting the image
// clears it from the row.
func TestSessionRowImage(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	img, err := db.PutImage([]byte("\x89PNG\r\n\x1a\nrow"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	plain := db.ContentFingerprint()
	d, err := db.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "claude", IconName: "bot", IconColor: "teal", IconImageID: img})
	if err != nil || d.IconImageID != img || d.IconName != "" || d.IconColor != "" {
		t.Fatalf("dyn create: %+v %v", d, err)
	}
	if db.ContentFingerprint() == plain {
		t.Fatal("an image row must change the fingerprint")
	}
	c, err := db.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CopyDynSessionsToConnection(folder, "k1", c.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListTerminalSessions(c.ID)
	if err != nil || len(rows) != 1 || rows[0].IconImageID != img {
		t.Fatalf("pin lost the image: %+v %v", rows, err)
	}
	if n, err := db.DeleteUnusedImages(); err != nil || n != 0 {
		t.Fatalf("an image used only by session rows was deleted: %d %v", n, err)
	}
	list, _ := db.ListImageIDs()
	if len(list) != 1 || list[0].UseCount != 2 {
		t.Fatalf("use count: %+v", list)
	}
	if n, err := db.DeleteImage(img); err != nil || n != 2 {
		t.Fatalf("delete image cleared %d rows: %v", n, err)
	}
	if rows, _ = db.ListTerminalSessions(c.ID); rows[0].IconImageID != "" {
		t.Fatalf("row kept a deleted image: %+v", rows[0])
	}
	// Clearing goes through the input too.
	in := rows[0].Input(rows[0].Name)
	in.IconImageID = ""
	if r, err := db.UpdateTerminalSession(rows[0].ID, in); err != nil || r.IconImageID != "" {
		t.Fatalf("clear: %+v %v", r, err)
	}
}

// A pull from an app without the session table (and without the image
// only this machine's rows use): the rows are kept, and so is the image
// they wear, rather than the row falling back to its default icon.
func TestMirrorKeepsAKeptRowsImage(t *testing.T) {
	src, _, key := dynSessionFixture(t)
	img, err := src.PutImage([]byte("\x89PNG\r\n\x1a\nrow"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "claude", IconImageID: img}); err != nil {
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
	for _, q := range []string{`PRAGMA foreign_keys = OFF`, `DELETE FROM images`, `DROP TABLE dynamic_entry_sessions`} {
		if _, err := src.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dst.MirrorFromWith(vacuumCopy(t, src), ShadowTrust{}); err != nil {
		t.Fatalf("pull failed on the missing image: %v", err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions WHERE name = 'claude' AND icon_image_id = ?`, img); n != 1 {
		t.Fatalf("kept row lost its image: %d", n)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM images WHERE id = ?`, img); n != 1 {
		t.Fatalf("kept row's image gone from the library: %d", n)
	}
}

// A cached catalog image (catimg- plus a sha256, longer than a built-in
// icon name) is accepted on a row.
func TestSessionRowCatalogImage(t *testing.T) {
	db, conn := sessionFixture(t)
	id, err := db.PutCatalogImage(strings.Repeat("ab", 32), "image/png", []byte("\x89PNG\r\n\x1a\ncat"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := db.CreateTerminalSessionWith(conn, TerminalSessionInput{Name: "build", IconImageID: id})
	if err != nil || r.IconImageID != id {
		t.Fatalf("catalog image on a row: %+v %v", r, err)
	}
}

// The same bytes uploaded on two machines get two ids; a kept row whose id
// the snapshot's library has under the other id takes that one instead of
// losing its icon.
func TestMirrorRemapsAKeptRowsImageByContent(t *testing.T) {
	src, _, key := dynSessionFixture(t)
	dst, err := Open(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := dst.MirrorFrom(vacuumCopy(t, src)); err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\nsame")
	mine, err := dst.PutImage(png, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.CreateTerminalSessionWith(key, TerminalSessionInput{Name: "claude", IconImageID: mine}); err != nil {
		t.Fatal(err)
	}
	theirs, err := src.PutImage(png, "image/png")
	if err != nil || theirs == mine {
		t.Fatalf("ids %q %q %v", mine, theirs, err)
	}
	if _, err := src.conn.Exec(`DROP TABLE dynamic_entry_sessions`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.MirrorFromWith(vacuumCopy(t, src), ShadowTrust{}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_sessions WHERE name = 'claude' AND icon_image_id = ?`, theirs); n != 1 {
		t.Fatalf("kept row not remapped to the library's copy: %d", n)
	}
}

// A cached catalog image a session row wears is in use: the catalog prune
// leaves it.
func TestCatalogImagePruneKeepsSessionImage(t *testing.T) {
	db, conn := sessionFixture(t)
	id, err := db.PutCatalogImage(strings.Repeat("cd", 32), "image/png", []byte("\x89PNG\r\n\x1a\ncat2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTerminalSessionWith(conn, TerminalSessionInput{Name: "build", IconImageID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PruneCatalogImages(nil); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM images WHERE id = ?`, id); n != 1 {
		t.Fatal("pruned a catalog image a session row wears")
	}
}
