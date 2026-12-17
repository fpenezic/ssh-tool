package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func u16(v uint16) *uint16 { return &v }
func sp(v string) *string  { return &v }

func dynForwardDescs(t *testing.T, db *DB, key string) string {
	t.Helper()
	list, err := db.ListPortForwards(key)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		if f.ConnectionID != key {
			t.Fatalf("forward %s listed under %q, want %q", f.ID, f.ConnectionID, key)
		}
		names = append(names, f.Description)
	}
	return strings.Join(names, ",")
}

func TestDynForwardsCRUD(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	web, err := db.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "local", LocalPort: u16(8080),
		RemoteHost: sp("127.0.0.1"), RemotePort: u16(80), Description: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if web.ConnectionID != key || web.Kind != "local" || *web.LocalPort != 8080 {
		t.Fatalf("created = %+v", web)
	}
	socks, err := db.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", LocalPort: u16(1080), AutoStart: true, Description: "socks"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreatePortForward(NewPortForward{ConnectionID: "dyn:e2", Kind: "dynamic", Description: "other"}); err != nil {
		t.Fatal(err)
	}
	if got := dynForwardDescs(t, db, key); got != "socks,web" {
		t.Fatalf("list = %q", got)
	}
	// Connections' listing stays theirs; the listed hosts' come apart.
	if all, _ := db.ListAllPortForwards(); len(all) != 0 {
		t.Fatalf("connection listing shows inventory forwards: %d", len(all))
	}
	if listed, err := db.ListListedDynForwards(); err != nil || len(listed) != 3 {
		t.Fatalf("listed = %+v, %v", listed, err)
	}

	// Get, update, bookmarks, disable, delete go through the usual calls.
	got, err := db.GetPortForward(socks.ID)
	if err != nil || got.ConnectionID != key || !got.AutoStart || got.Kind != "dynamic" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	mode := "isolated"
	up, err := db.UpdatePortForward(UpdatePortForward{ID: web.ID, LocalPort: u16(8081), Description: sp("web ui"), BrowserMode: &mode})
	if err != nil || *up.LocalPort != 8081 || up.Description != "web ui" || up.BrowserMode != "isolated" || up.ConnectionID != key {
		t.Fatalf("update = %+v, %v", up, err)
	}
	bms := []ProxyBookmark{{Name: "intranet", URL: "http://intranet.example.com", InTree: true}}
	if err := db.SetPortForwardBookmarks(socks.ID, bms); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPortForwardDisabled(socks.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetPortForward(socks.ID)
	if len(got.Bookmarks) != 1 || !got.Bookmarks[0].InTree || !got.Disabled {
		t.Fatalf("after bookmarks + disable = %+v", got)
	}
	if err := db.DeletePortForward(web.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePortForward(web.ID); err != ErrNotFound {
		t.Fatalf("second delete = %v", err)
	}
	if _, err := db.GetPortForward("nope"); err != ErrNotFound {
		t.Fatalf("get unknown = %v", err)
	}

	// A refresh that keeps the host keeps its forwards.
	if err := db.ReplaceDynamicEntries(folder, []DynamicEntry{{ID: "e9", ExternalID: "k1", Name: "web1", Hostname: "web1.example.com", Kind: "host"}}); err != nil {
		t.Fatal(err)
	}
	if got := dynForwardDescs(t, db, "dyn:e9"); got != "socks" {
		t.Fatalf("after refresh = %q", got)
	}
	// Not listed now: kept, but cannot be read as a host's.
	if _, err := db.GetPortForward(countDynForwardID(t, db, "other")); err == nil {
		t.Fatal("a forward whose host is not listed was returned")
	}
	// Its browser mode still reads, for a listener already running.
	otherID := countDynForwardID(t, db, "other")
	if err := db.execDynForward(`UPDATE dynamic_entry_forwards SET browser_mode = 'isolated' WHERE id = ?`, otherID); err != nil {
		t.Fatal(err)
	}
	if m := db.PortForwardBrowserMode(otherID); m != "isolated" {
		t.Fatalf("browser mode of an unlisted host's forward = %q", m)
	}
	if m := db.PortForwardBrowserMode("nope"); m != "" {
		t.Fatalf("browser mode of no forward = %q", m)
	}
	// Pruned with the host, gone with the folder.
	if err := db.PruneDynamicEntryPrefs(folder, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_forwards WHERE external_id = 'k2'`); n != 0 {
		t.Fatalf("k2 forwards survived the prune: %d", n)
	}
	if err := db.DeleteFolder(folder); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, db, `SELECT COUNT(*) FROM dynamic_entry_forwards`); n != 0 {
		t.Fatalf("%d forwards outlived their folder", n)
	}
}

func countDynForwardID(t *testing.T, db *DB, desc string) string {
	t.Helper()
	var id string
	if err := db.conn.QueryRow(`SELECT id FROM dynamic_entry_forwards WHERE description = ?`, desc).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCopyDynForwardsToConnection(t *testing.T) {
	db, folder, key := dynSessionFixture(t)
	f, err := db.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", LocalPort: u16(1080), Description: "socks"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetPortForwardBookmarks(f.ID, []ProxyBookmark{{Name: "wiki", URL: "http://wiki.example.com", InTree: true}}); err != nil {
		t.Fatal(err)
	}
	mode := "persistent"
	if _, err := db.UpdatePortForward(UpdatePortForward{ID: f.ID, BrowserMode: &mode}); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(NewConnection{Name: "web1", Hostname: "web1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := db.CopyDynForwardsToConnection(folder, "k1", c.ID)
	if err != nil || n != 1 {
		t.Fatalf("copied %d, %v", n, err)
	}
	list, err := db.ListPortForwards(c.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("connection forwards = %+v, %v", list, err)
	}
	g := list[0]
	if g.Kind != "dynamic" || *g.LocalPort != 1080 || g.BrowserMode != "persistent" || len(g.Bookmarks) != 1 || !g.Bookmarks[0].InTree {
		t.Fatalf("copy = %+v", g)
	}
	// Copied, not moved: the host keeps its own.
	if got := dynForwardDescs(t, db, key); got != "socks" {
		t.Fatalf("host forwards after the copy = %q", got)
	}
}

func TestDynForwardsFingerprint(t *testing.T) {
	db, _, key := dynSessionFixture(t)
	before := db.ContentFingerprint()
	if strings.Contains(before, "dynforwards=") {
		t.Fatal("an empty table signs")
	}
	f, err := db.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", Description: "socks"})
	if err != nil {
		t.Fatal(err)
	}
	fp1 := db.ContentFingerprint()
	if fp1 == before || FingerprintSegments(fp1)["dynforwards"] == "" {
		t.Fatalf("a new forward did not change the fingerprint: %q", fp1)
	}
	if err := db.SetPortForwardBookmarks(f.ID, []ProxyBookmark{{Name: "a", URL: "http://a.example.com"}}); err != nil {
		t.Fatal(err)
	}
	if fp2 := db.ContentFingerprint(); fp2 == fp1 {
		t.Fatal("a bookmark edit did not change the fingerprint")
	}
}

func TestMirrorDynForwards(t *testing.T) {
	src, folder, key := dynSessionFixture(t)
	if _, err := src.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", Description: "socks"}); err != nil {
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
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_forwards WHERE folder_id = ?`, folder); n != 1 {
		t.Fatalf("forwards not mirrored: %d", n)
	}

	// A snapshot from an app before the table: this machine keeps its rows.
	if _, err := src.conn.Exec(`DROP TABLE dynamic_entry_forwards`); err != nil {
		t.Fatal(err)
	}
	old := vacuumCopy(t, src)
	info, err := dst.MirrorFromWith(old, ShadowTrust{})
	if err != nil {
		t.Fatal(err)
	}
	if !info.KeptSessions {
		t.Fatal("kept forwards not reported (the next sync would not push them back)")
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_forwards`); n != 1 {
		t.Fatalf("after an older snapshot: %d forwards", n)
	}
}

// An app before migration 39 that restored a newer snapshot whole carries
// the table frozen under its own nonce: its push must not replace this
// machine's forwards, a current one must.
func TestMirrorIgnoresDynForwardsFromAnOlderApp(t *testing.T) {
	src, _, key := dynSessionFixture(t)
	if _, err := src.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", Description: "socks"}); err != nil {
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
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_forwards`); n != 1 {
		t.Fatalf("a current push did not bring its forwards: %d", n)
	}

	old := vacuumCopy(t, src)
	if err := ShadowSnapshot(old, "n-restored"); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	// What a v38 app pushes: its own marks for what it knows, none for this.
	for _, q := range []string{`DELETE FROM dynamic_entry_forwards`, `UPDATE catalog_shadow_meta SET nonce = 'n-older'`,
		`UPDATE catalog_shadow_dynsessions_meta SET nonce = 'n-older'`, `UPDATE catalog_shadow_sessions_meta SET nonce = 'n-older'`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	if _, err := dst.MirrorFromWith(old, ShadowTrust{FromSync: true, Nonce: "n-older"}); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM dynamic_entry_forwards`); n != 1 {
		t.Fatalf("an older app's empty table wiped this machine's forwards: %d left", n)
	}
	if n := countWhere(t, dst, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'catalog_shadow_dynforwards_meta'`); n != 0 {
		t.Fatal("the snapshot mark leaked into the live store")
	}
}

func TestStagedRestoreKeepsDynForwards(t *testing.T) {
	db, _, key := dynSessionFixture(t)
	if _, err := db.CreatePortForward(NewPortForward{ConnectionID: key, Kind: "dynamic", Description: "socks"}); err != nil {
		t.Fatal(err)
	}
	snap := vacuumCopy(t, db)
	raw, err := sql.Open("sqlite", snap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TABLE dynamic_entry_forwards`); err != nil {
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
		t.Fatal("staged the older file as it is: the forwards would be gone after the restart")
	}
	if n := rawCount(t, staged, `SELECT COUNT(*) FROM dynamic_entry_forwards`); n != 1 {
		t.Fatalf("staged store has %d forwards", n)
	}
}
