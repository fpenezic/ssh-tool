package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestDynLinksToOwnConnection(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, err := db.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID)
	if err != nil || l.ConnectionID != c.ID || l.RemoteUUID != "" || l.LocalID != c.ID {
		t.Fatalf("link = %+v, %v", l, err)
	}
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != c.ID {
		t.Fatalf("linked = %q", id)
	}
	if got, _ := db.GetLinkForConnection(c.ID); got == nil || got.ExternalID != "k1" || got.Name != "web1" {
		t.Fatalf("link for connection = %+v", got)
	}
	ids, _ := db.ListLinkedExternalIDs(folder)
	if _, ok := ids["k1"]; !ok || len(ids) != 1 {
		t.Fatalf("linked ids = %v", ids)
	}
	// Relinking replaces; the connection gone: the host is not hidden.
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteConnection(c.ID); err != nil {
		t.Fatal(err)
	}
	if ids, _ := db.ListLinkedExternalIDs(folder); len(ids) != 0 {
		t.Fatalf("a link to a deleted connection still hides its host: %v", ids)
	}
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != "" {
		t.Fatalf("linked to a deleted connection: %q", id)
	}
	// Pruned with the host, gone with the folder.
	if err := db.PruneDynamicEntryPrefs(folder, []string{"k2"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_links`); n != 0 {
		t.Fatalf("link survived the prune: %d", n)
	}
	c2, _ := db.CreateConnection(NewConnection{Name: "gw2", Hostname: "web2.example.com"})
	if _, err := db.LinkDynamicEntry(folder, "k2", "web2", c2.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteFolder(folder); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_links`); n != 0 {
		t.Fatalf("link outlived its folder: %d", n)
	}
}

// A catalog record is kept by catalog + remote uuid: its local id may be
// rebuilt, the link follows the record.
func TestDynLinksToCatalogConnection(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, err := db.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	asCatalog(t, db, `UPDATE connections SET catalog_id = 'cat1', remote_uuid = 'u-1' WHERE id = ?`, c.ID)
	l, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID)
	if err != nil || l.CatalogID != "cat1" || l.RemoteUUID != "u-1" || l.ConnectionID != "" {
		t.Fatalf("link = %+v, %v", l, err)
	}
	// The record materialised again under a new local id.
	asCatalog(t, db, `UPDATE connections SET id = 'new-local' WHERE id = ?`, c.ID)
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != "new-local" {
		t.Fatalf("link did not follow the record: %q", id)
	}
	if got, _ := db.GetLinkForConnection("new-local"); got == nil || got.ExternalID != "k1" {
		t.Fatalf("link for connection = %+v", got)
	}
}

// asCatalog runs one write as the catalog writer (the guard triggers refuse
// anyone else on catalog rows).
func asCatalog(t *testing.T, db *DB, q string, args ...any) {
	t.Helper()
	tx, err := db.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := beginCatalogWrite(tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
	if err := endCatalogWrite(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestPinnedConnectionFor(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, _ := db.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err := db.AddPinnedDynamicEntry(PinnedDynamicEntry{FolderID: folder, ExternalID: "k1", ConnectionID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if id, err := db.PinnedConnectionFor(folder, "k1"); err != nil || id != c.ID {
		t.Fatalf("pinned = %q, %v", id, err)
	}
	if id, err := db.PinnedConnectionFor(folder, "k2"); err != nil || id != "" {
		t.Fatalf("not pinned = %q, %v", id, err)
	}
}

func TestDynLinksSync(t *testing.T) {
	src, folder, _ := dynSessionFixture(t)
	c, _ := src.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	before := src.ContentFingerprint()
	if strings.Contains(before, "dynlinks=") {
		t.Fatal("an empty table signs")
	}
	if _, err := src.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	if fp := src.ContentFingerprint(); fp == before || FingerprintSegments(fp)["dynlinks"] == "" {
		t.Fatalf("a link did not change the fingerprint: %q", fp)
	}
	dst, err := Open(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := dst.MirrorFrom(vacuumCopy(t, src)); err != nil {
		t.Fatal(err)
	}
	if id, _ := dst.LinkedConnectionFor(folder, "k1"); id != c.ID {
		t.Fatalf("link not mirrored: %q", id)
	}
	// A snapshot from an app before the table keeps this machine's links.
	if _, err := src.conn.Exec(`DROP TABLE dynamic_entry_links`); err != nil {
		t.Fatal(err)
	}
	info, err := dst.MirrorFromWith(vacuumCopy(t, src), ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	if !info.KeptSessions || countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_links`) != 1 {
		t.Fatalf("older snapshot dropped the link (kept=%v)", info.KeptSessions)
	}
	// And a restart-time restore of such a snapshot merges.
	snap := vacuumCopy(t, dst)
	raw, _ := sql.Open("sqlite", snap)
	if _, err := raw.Exec(`DROP TABLE dynamic_entry_links`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	staged, cleanup, err := dst.PrepareStagedStore(snap, ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	if staged == snap || rawCount(t, staged, `SELECT COUNT(*) FROM dynamic_entry_links`) != 1 {
		t.Fatal("staged restore loses the link")
	}
}

// Converting the folder to static drops the dynamic side (entries, the
// dynamic_folders row) but not the folder: a link keeps resolving, so a
// jump chain naming the host still reaches its connection.
func TestDynLinkOutlivesConvertToStatic(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, _ := db.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteDynamicFolder(folder); err != nil {
		t.Fatal(err)
	}
	if id, err := db.LinkedConnectionFor(folder, "k1"); err != nil || id != c.ID {
		t.Fatalf("after convert: %q, %v", id, err)
	}
}

// A catalog connection kept as the user's own (removed from the catalog,
// or the whole catalog kept local) loses its catalog identity: its links
// move to its local id and keep resolving.
func TestDynLinkFollowsCatalogConnectionKeptLocal(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	cat, err := db.CreateCatalog(NewCatalog{Name: "Team", BaseURL: "https://catalog.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	asCatalog(t, db, `UPDATE connections SET catalog_id = ?, remote_uuid = 'u-1' WHERE id = ?`, cat.ID, c.ID)
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	asCatalog(t, db, `UPDATE connections SET catalog_state = 'removed' WHERE id = ?`, c.ID)
	if err := db.KeepRemovedConnectionLocal(c.ID, InheritableSettings{}); err != nil {
		t.Fatal(err)
	}
	ls, err := db.ListDynamicEntryLinks()
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 1 || ls[0].LocalID != c.ID || ls[0].ConnectionID != c.ID || ls[0].RemoteUUID != "" {
		t.Fatalf("link after keep-local = %+v", ls)
	}
}

// The store holds one host per connection whatever the caller checked: a
// second host linked to the same connection is refused.
func TestDynLinkOneHostPerConnection(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, err := db.CreateConnection(NewConnection{Name: "gw", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.LinkDynamicEntry(folder, "k2", "web2", c.ID); !errors.Is(err, ErrConnectionLinked) {
		t.Fatalf("second host on the same connection: %v", err)
	}
	// Relinking the same host to the same connection is fine.
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
}

// Unlink removes only the link it read: one replaced meanwhile (a sync
// pull naming another connection) stays.
func TestUnlinkExactLeavesAReplacedLink(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	a, _ := db.CreateConnection(NewConnection{Name: "a", Hostname: "a.example.com"})
	b, _ := db.CreateConnection(NewConnection{Name: "b", Hostname: "b.example.com"})
	read, err := db.LinkDynamicEntry(folder, "k1", "web1", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", b.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.UnlinkExact(*read); err != ErrLinkChanged {
		t.Fatalf("unlink of a replaced link = %v", err)
	}
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != b.ID {
		t.Fatalf("successor link gone: %q", id)
	}
	cur, _ := db.GetLinkForConnection(b.ID)
	if err := db.UnlinkExact(*cur); err != nil {
		t.Fatal(err)
	}
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != "" {
		t.Fatalf("still linked: %q", id)
	}
}

// A relink to the same connection is a new link: an unlink of the row read
// before it removes nothing.
func TestUnlinkExactKeepsARelinkToTheSameConnection(t *testing.T) {
	db, folder, _ := dynSessionFixture(t)
	c, _ := db.CreateConnection(NewConnection{Name: "c", Hostname: "c.example.com"})
	read, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LinkDynamicEntry(folder, "k1", "web1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.UnlinkExact(*read); err != ErrLinkChanged {
		t.Fatalf("unlink of a relinked host = %v", err)
	}
	if id, _ := db.LinkedConnectionFor(folder, "k1"); id != c.ID {
		t.Fatalf("relink gone: %q", id)
	}
}

// A pull that brings a pin for a host this machine has linked (an older
// app pinned it): the pin wins and the link goes, reported for a push back.
func TestMirrorPinSupersedesLink(t *testing.T) {
	src, folder, _ := dynSessionFixture(t)
	// The linked connection exists on both sides.
	gw, err := src.CreateConnection(NewConnection{Name: "gw", Hostname: "gw.example.com"})
	if err != nil {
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
	if _, err := dst.LinkDynamicEntry(folder, "k1", "web1", gw.ID); err != nil {
		t.Fatal(err)
	}
	// The other side pinned the same host; its snapshot has no links table
	// (an app before v40), so this machine's link is kept aside.
	pinned, err := src.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := src.AddPinnedDynamicEntry(PinnedDynamicEntry{FolderID: folder, ExternalID: "k1", ConnectionID: pinned.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.conn.Exec(`DROP TABLE dynamic_entry_links`); err != nil {
		t.Fatal(err)
	}
	info, err := dst.MirrorFromWith(vacuumCopy(t, src), ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := dst.LinkedConnectionFor(folder, "k1"); id != "" {
		t.Fatalf("host still linked to %q next to its pin", id)
	}
	if id, _ := dst.PinnedConnectionFor(folder, "k1"); id != pinned.ID {
		t.Fatalf("pin = %q", id)
	}
	if !info.KeptSessions {
		t.Fatal("reconciled state not reported for a push back")
	}
}
