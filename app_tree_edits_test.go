package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/store"
)

// A converted host keeps its forwards, with bookmarks, and its launchers, and
// nothing of them stays behind where no list shows it.
func TestConvertKeepsForwardsAndSessions(t *testing.T) {
	a := newDbTestApp(t)
	a.inventory = inventory.NewManager(a.db, nil, nil)
	path := filepath.Join(t.TempDir(), "team")
	if err := os.WriteFile(path, []byte("Host web\n  HostName web.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh", Provider: "ssh_config", Config: map[string]any{"path": path}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicFolderRefreshNow(f.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := a.db.ListDynamicEntries(f.ID)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	host, port := "localhost", uint16(8080)
	dyn := "dyn:" + entries[0].ID
	pf, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: dyn, Kind: "local", RemoteHost: &host, RemotePort: &port, AutoStart: true, Description: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetPortForwardBookmarks(pf.ID, []store.ProxyBookmark{{Name: "admin", URL: "http://127.0.0.1:{port}/admin"}}); err != nil {
		t.Fatal(err)
	}
	// One saved without a target does not stop it.
	bad, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: dyn, Kind: "local", RemoteHost: &host, RemotePort: &port, Description: "zz"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.UpdatePortForward(store.UpdatePortForward{ID: bad.ID, ClearRemotePort: true}); err != nil {
		t.Fatal(err)
	}
	ts, err := a.db.CreateTerminalSessionWith(dyn, store.TerminalSessionInput{Name: "renamed"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	conns, err := a.db.ListConnections(&f.ID)
	if err != nil || len(conns) != 1 {
		t.Fatal(conns, err)
	}
	// A rename that the server refuses goes back, also when the row has moved.
	back, err := a.db.UpdateTerminalSessionOwned(ts.ID, store.TerminalSessionInput{Name: "logs"}, dyn)
	if err != nil || back.ConnectionID != conns[0].ID {
		t.Errorf("rollback: %+v %v", back, err)
	}
	fs, err := a.db.ListPortForwards(conns[0].ID)
	if err != nil || len(fs) != 2 || fs[0].ID != pf.ID || !fs[0].AutoStart || fs[0].Description != "web" || len(fs[0].Bookmarks) != 1 || fs[0].Bookmarks[0].Name != "admin" {
		t.Errorf("forwards %+v %v", fs, err)
	}
	ss, err := a.db.ListTerminalSessions(conns[0].ID)
	if err != nil || len(ss) != 1 || ss[0].Name != "logs" {
		t.Errorf("sessions %+v %v", ss, err)
	}
	for _, tab := range []string{"dynamic_entry_forwards", "dynamic_entry_sessions"} {
		var n int
		if err := a.db.Conn().QueryRow(`SELECT COUNT(*) FROM ` + tab).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d left, %v", tab, n, err)
		}
	}
}

// A pinned host has its copies already: its own sessions go, those that were
// never copied (a pin from another machine) and its forwards stay.
func TestConvertLeavesWhatAPinDidNotCopy(t *testing.T) {
	a := newDbTestApp(t)
	a.inventory = inventory.NewManager(a.db, nil, nil)
	path := filepath.Join(t.TempDir(), "team")
	if err := os.WriteFile(path, []byte("Host web\n  HostName web.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh", Provider: "ssh_config", Config: map[string]any{"path": path}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicFolderRefreshNow(f.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := a.db.ListDynamicEntries(f.ID)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	dyn := "dyn:" + entries[0].ID
	for _, n := range []string{"copied", "not copied"} {
		if _, err := a.db.CreateTerminalSessionWith(dyn, store.TerminalSessionInput{Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := a.PinDynamicEntry(PinDynamicEntryInput{FolderID: f.ID, EntryID: entries[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Conn().Exec(`DELETE FROM terminal_sessions WHERE connection_id = ? AND name = 'not copied'`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := a.db.Conn().QueryRow(`SELECT group_concat(name) FROM dynamic_entry_sessions`).Scan(&left); err != nil || left != "not copied" {
		t.Errorf("left %q, %v", left, err)
	}
}

// One notice for a login that reads more than one thing from an old copy, none
// for a fresh one.
func TestOldCopyNotice(t *testing.T) {
	was := oldCopyNotice
	defer func() { oldCopyNotice = was }()
	var said []string
	oldCopyNotice = func(_ *App, m string) { said = append(said, m) }
	a := &App{}
	c := &store.CredentialRef{ID: "c", Name: "db admin", Config: map[string]any{"keepass_ref": map[string]any{"db_id": "d", "entry_uuid": "e", "field": "password"}}}
	for _, step := range []struct {
		fresh string
		want  int
	}{{"cached", 0}, {"stale", 1}, {"stale", 1}, {"fetched", 1}, {"stale", 2}} {
		a.noteOldCopy(c, step.fresh)
		if len(said) != step.want {
			t.Fatalf("after %s: %q", step.fresh, said)
		}
	}
	// Another one that can be read (Infisical: another secret) changes nothing.
	other := *c
	other.ID = "o"
	a.noteOldCopy(&other, "cached")
	a.noteOldCopy(c, "stale")
	if len(said) != 2 {
		t.Errorf("after another credential was read: %q", said)
	}
	a.storesRefreshed()
	a.noteOldCopy(c, "stale")
	a.oldCopyTold[c.ID] = time.Now().Add(-2 * oldCopyAgain)
	a.noteOldCopy(c, "stale")
	if len(said) != 4 {
		t.Errorf("after a refresh by hand, and two hours later: %q", said)
	}
	if said[0] != "db admin: the KeePass database could not be read now, the last copy is used." {
		t.Errorf("%q", said[0])
	}
}
