package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// A folder on an ssh config: the way to a host goes through its neighbour, as
// that one is opened itself, and still does once the folder is static.
func TestSSHConfigFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	path := filepath.Join(dir, "team")
	if err := os.WriteFile(path, []byte("Host edge\n  HostName edge.example.com\n  User gate\n  Port 2222\nHost web\n  User ops\n  ProxyJump edge\nHost open\n  ProxyJump none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, inventory: inventory.NewManager(db, nil, nil)}
	was, wasLinked := resolver.DynamicHostLookup, resolver.DynamicLinkedConn
	resolver.DynamicHostLookup, resolver.DynamicLinkedConn = a.dynamicHostForRef, nil
	t.Cleanup(func() { resolver.DynamicHostLookup, resolver.DynamicLinkedConn = was, wasLinked })

	cred, other := "folder-login", "other.example.com"
	f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh", Provider: "ssh_config", Config: map[string]any{"path": path},
		Settings: store.InheritableSettings{AuthRef: &cred, JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{Hostname: other}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicFolderRefreshNow(f.ID); err != nil {
		t.Fatal(err)
	}
	folders, err := db.ListFolders()
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, name string, c store.Connection, conns []store.Connection) {
		t.Helper()
		rs := resolver.ResolveWith(c, folders)
		if err := resolver.ExpandJumpRefs(&rs, c.ID, folders, resolver.LookupFrom(conns)); err != nil {
			t.Fatalf("%s %s: %v", when, name, err)
		}
		switch name {
		case "web":
			j := rs.JumpHost
			if *rs.Username != "ops" || rs.Port != 22 || j == nil || j.Via == nil || j.Hostname != other ||
				j.Via.Hostname != "edge.example.com" || *j.Via.Username != "gate" || *j.Via.Port != 2222 || *j.Via.AuthRef != cred {
				t.Errorf("%s web: %+v via %+v", when, rs, j)
			}
		case "open":
			if rs.JumpHost != nil {
				t.Errorf("%s open: the folder's jump host is used: %+v", when, rs.JumpHost)
			}
		}
	}
	entries, err := db.ListDynamicEntries(f.ID)
	if err != nil || len(entries) != 3 {
		t.Fatalf("%d hosts, %v", len(entries), err)
	}
	for i := range entries {
		check("dynamic", entries[i].Name, a.dynamicConnectionFor(&entries[i], ""), nil)
	}
	// Others jump through a host of the folder too.
	ref := resolver.DynRef(f.ID, "edge")
	hop := func() *store.JumpHostOverride {
		return &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{Hostname: "first.example.com", Via: &store.JumpHostSpec{ConnectionID: &ref}}}
	}
	user := "kept"
	outside, err := db.CreateConnection(store.NewConnection{Name: "outside", Hostname: "example.com", Overrides: store.InheritableSettings{Username: &user, JumpHost: hop()}})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := db.CreateFolder(store.NewFolder{Name: "elsewhere", Settings: store.InheritableSettings{Username: &user, JumpHost: hop()}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil || n != 3 {
		t.Fatalf("convert: %d, %v", n, err)
	}
	conns, err := db.ListConnections(&f.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		check("static", c.Name, c, conns)
	}
	var edge string
	for _, c := range conns {
		if c.Name == "edge" {
			edge = c.ID
		}
	}
	c, err := db.GetConnection(outside.ID)
	if err != nil {
		t.Fatal(err)
	}
	fo, err := db.GetFolder(elsewhere.ID)
	if err != nil {
		t.Fatal(err)
	}
	for n, o := range map[string]store.InheritableSettings{"connection": c.Overrides, "folder": fo.Settings} {
		if *o.Username != user || o.JumpHost.Chain.Hostname != "first.example.com" || *o.JumpHost.Chain.Via.ConnectionID != edge {
			t.Errorf("%s elsewhere: %+v", n, o.JumpHost.Chain.Via)
		}
	}
}

// A pinned host is a jump host too: its connection takes its place. A try that
// fails leaves nothing behind.
func TestConvertWithPinnedJumpHost(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	path := filepath.Join(dir, "team")
	if err := os.WriteFile(path, []byte("Host edge\n  HostName edge.example.com\nHost web\n  ProxyJump edge\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, inventory: inventory.NewManager(db, nil, nil)}
	f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh", Provider: "ssh_config", Config: map[string]any{"path": path}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicFolderRefreshNow(f.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := db.ListDynamicEntries(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	var pinned string
	for _, e := range entries {
		if e.Name == "edge" {
			c, err := a.PinDynamicEntry(PinDynamicEntryInput{FolderID: f.ID, EntryID: e.ID})
			if err != nil {
				t.Fatal(err)
			}
			pinned = c.ID
		}
	}
	// A chain that cannot be read stops it.
	ref := resolver.DynRef(f.ID, "edge")
	bad, err := db.CreateConnection(store.NewConnection{Name: "bad", Hostname: "example.com", Overrides: store.InheritableSettings{SSHOptions: map[string]string{"x": ref}}})
	if err != nil {
		t.Fatal(err)
	}
	set := func(chain string) {
		if err := db.WithTx(func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE connections SET overrides_json = json_set(overrides_json, '$.jump_host', json(?)) WHERE id = ?`, chain, bad.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"kind":5}`)
	if _, err := a.ConvertDynamicFolderToStatic(f.ID); err == nil {
		t.Fatal("an unreadable chain is passed over")
	}
	if cs, err := db.ListConnections(&f.ID); err == nil && len(cs) != 1 {
		t.Fatalf("left behind by the failed try: %d", len(cs))
	}
	if df, err := db.GetDynamicFolder(f.ID); err != nil || df == nil {
		t.Fatalf("the inventory is gone all the same: %v", err)
	}
	set(`{"kind":"none"}`)
	if n, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil || n != 1 {
		t.Fatalf("%d, %v", n, err)
	}
	cs, err := db.ListConnections(&f.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Name == "web" && *c.Overrides.JumpHost.Chain.ConnectionID != pinned {
			t.Errorf("jumps through %s", *c.Overrides.JumpHost.Chain.ConnectionID)
		}
	}
}
