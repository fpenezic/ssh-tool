package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"ssh-tool/internal/importer/sshconfig"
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Conn().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// What the user chose for a catalog's rows is changed where it is kept.
	ref := resolver.DynRef(f.ID, "edge")
	exec(`INSERT INTO catalog_bindings (catalog_id, slot_uuid, kind, target_id, updated_at) VALUES ('cat', 'slot', 'jump', ?, 1)`, ref)
	exec(`INSERT INTO catalog_overrides (catalog_id, remote_uuid, kind, json, updated_at) VALUES ('cat', 'rec', 'folder', ?, 1)`, `{"later":12345678901234567890,"settings":{"jump_host":{"kind":"chain","chain":{"hostname":"","connection_id":"`+ref+`"}}}}`)
	exec(`CREATE TRIGGER no_way BEFORE DELETE ON dynamic_folders BEGIN SELECT RAISE(ABORT, 'no way'); END`)
	if _, err := a.ConvertDynamicFolderToStatic(f.ID); err == nil {
		t.Fatal("a failure is passed over")
	}
	if cs, err := db.ListConnections(&f.ID); err != nil || len(cs) != 1 {
		t.Fatalf("left behind by the failed try: %d, %v", len(cs), err)
	}
	exec(`DROP TRIGGER no_way`)
	if n, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil || n != 1 {
		t.Fatalf("%d, %v", n, err)
	}
	var bound, over string
	if err := db.Conn().QueryRow(`SELECT b.target_id, o.json FROM catalog_bindings b, catalog_overrides o`).Scan(&bound, &over); err != nil {
		t.Fatal(err)
	}
	if bound != pinned || !strings.Contains(over, `"connection_id":"`+pinned+`"`) || !strings.Contains(over, "12345678901234567890") {
		t.Errorf("the catalog's choices: %s, %s", bound, over)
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

// A jump host the config names no user for signs in as this machine's user,
// not as the user of the host behind it.
func TestSSHConfigHopUser(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	path := filepath.Join(dir, "c")
	if err := os.WriteFile(path, []byte("Host edge\nHost db2\nHost db\n  User postgres\n  ProxyJump edge,mid.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, inventory: inventory.NewManager(db, nil, nil)}
	was := resolver.DynamicHostLookup
	resolver.DynamicHostLookup = a.dynamicHostForRef
	t.Cleanup(func() { resolver.DynamicHostLookup = was })
	ops := "ops"
	cred, err := db.CreateCredential(store.NewCredential{Kind: "agent", Name: "ops", DefaultUsername: &ops})
	if err != nil {
		t.Fatal(err)
	}
	hops := func(when string, rs store.ResolvedSettings, want string) {
		t.Helper()
		n := 0
		for h := rs.JumpHost; h != nil; h = h.Via {
			if n++; h.Username == nil || *h.Username != want {
				t.Errorf("%s: %s signs in as %v, want %s", when, h.Hostname, h.Username, want)
			}
		}
		if n != 2 {
			t.Errorf("%s: %d hops", when, n)
		}
	}
	for _, folderUser := range []string{"", "team"} {
		var in store.InheritableSettings
		want := me.Username[strings.LastIndex(me.Username, `\`)+1:]
		if folderUser != "" {
			in.Username, want = &folderUser, folderUser
		}
		f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh" + folderUser, Provider: "ssh_config", Config: map[string]any{"path": path}, Settings: in})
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
		es, err := db.ListDynamicEntries(f.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range es {
			c := a.dynamicConnectionFor(&es[i], "")
			if es[i].Name == "edge" && c.Overrides.Username != nil {
				t.Errorf("opened itself it is asked for, got %s", *c.Overrides.Username)
			}
			if es[i].Name != "db" {
				continue
			}
			rs, err := resolver.ResolveWithRefs(db, c, folders)
			if err != nil {
				t.Fatal(err)
			}
			hops("dynamic", rs, want)
		}
		// Pinned with a credential that has a user: that one counts.
		for _, e := range es {
			if e.Name != "db2" {
				continue
			}
			c, err := a.PinDynamicEntry(PinDynamicEntryInput{FolderID: f.ID, EntryID: e.ID, OverrideCredentialID: cred.ID})
			if err != nil {
				t.Fatal(err)
			}
			if c.Overrides.Username != nil {
				t.Errorf("the credential's user is hidden by %s", *c.Overrides.Username)
			}
		}
		if _, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil {
			t.Fatal(err)
		}
		cs, err := db.ListConnections(&f.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			if c.Name == "edge" && folderUser != "" && c.Overrides.Username != nil {
				t.Error("the folder's user is no longer inherited")
			}
			if c.Name == "db" {
				rs, err := resolver.ResolveWithRefs(db, c, folders)
				if err != nil {
					t.Fatal(err)
				}
				hops("static", rs, want)
			}
		}
	}
}

// Add, change and remove a host through the folder.
func TestSSHConfigHostInTheApp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	db, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db, inventory: inventory.NewManager(db, nil, nil)}
	f, err := a.DynamicFolderCreate(DynamicFolderCreateInput{Name: "ssh", Provider: "ssh_config", Config: map[string]any{"host_pattern": "!hidden"}})
	if err != nil {
		t.Fatal(err)
	}
	h := sshconfig.HostLines{Name: "web", Address: "web.example.com"}
	r, err := a.SSHConfigHostSave(f.ID, h, false, false)
	if err != nil || !r.NeedsInclude || !r.NewConfig {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err = a.SSHConfigHostSave(f.ID, h, false, true); err != nil || r.EntryID == "" {
		t.Fatalf("%+v %v", r, err)
	}
	row := r.EntryID
	h.Port = 2222
	if r, err = a.SSHConfigHostSave(f.ID, h, true, false); err != nil || r.EntryID != row {
		t.Fatalf("the row is another one: %+v %v", r, err)
	}
	if got, err := a.SSHConfigHostGet(f.ID, "web"); err != nil || *got != h {
		t.Errorf("%+v %v", got, err)
	}
	if r, err = a.SSHConfigHostSave(f.ID, sshconfig.HostLines{Name: "hidden"}, false, false); err != nil || !r.Hidden || r.EntryID != "" {
		t.Errorf("%+v %v", r, err)
	}
	if err := a.SSHConfigHostRemove(f.ID, "web"); err != nil {
		t.Fatal(err)
	}
	if entries, err := db.ListDynamicEntries(f.ID); err != nil || len(entries) != 0 {
		t.Errorf("%+v %v", entries, err)
	}
	static, err := db.CreateFolder(store.NewFolder{Name: "static"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SSHConfigHostSave(static.ID, h, false, true); err == nil {
		t.Error("written for a folder that follows no ssh config")
	}
}
