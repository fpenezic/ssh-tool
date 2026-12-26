package main

import (
	"testing"

	"ssh-tool/internal/importer/sshconfig"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// The jump host of an import moves to the folder, and every connection still
// goes the way it went.
func TestImportFolderJump(t *testing.T) {
	a := newDbTestApp(t)
	fail := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f, err := a.db.CreateFolder(store.NewFolder{Name: "Alder"})
	fail(err)
	sub, err := a.db.CreateFolder(store.NewFolder{Name: "Office", ParentID: &f.ID})
	fail(err)
	_, err = a.db.CreateConnection(store.NewConnection{FolderID: &sub.ID, Name: "printer", Hostname: "printer.example.com"})
	fail(err)
	cfg, err := sshconfig.Parse("Host outer\n HostName outer.example.com\nHost gw\n HostName gw.example.com\n ProxyJump outer\nHost web1 web2 web3\n ProxyJump gw\nHost odd\n ProxyJump outer\nHost public\n HostName public.example.com\n")
	fail(err)
	_, err = sshconfig.Apply(a.db, cfg, f.ID)
	fail(err)

	ways := func() map[string]string {
		conns, err := a.db.ListConnections(nil)
		fail(err)
		out := map[string]string{}
		for _, c := range conns {
			s, err := resolver.ResolveConnection(a.db, c.ID)
			fail(err)
			way := ""
			for j := s.JumpHost; j != nil; j = j.Via {
				way += j.Hostname + " "
			}
			out[c.Name] = way
		}
		return out
	}
	before := ways()
	o, err := a.ImportFolderJump(f.ID)
	fail(err)
	if o == nil || o.Jump != "gw" || o.Count < 2 || o.FolderName != "Alder" {
		t.Fatalf("offer %+v", o)
	}
	if err := a.ImportFolderJumpTake(f.ID, "old"); err == nil {
		t.Fatal("an offer that is out of date was taken")
	}
	fail(a.ImportFolderJumpTake(f.ID, o.Key))
	after := ways()
	for n, w := range before {
		if after[n] != w {
			t.Errorf("%s went %q, now %q", n, w, after[n])
		}
	}
	conns, err := a.db.ListConnections(nil)
	fail(err)
	inherit := 0
	for _, c := range conns {
		if c.Overrides.JumpHost == nil && before[c.Name] != "" && c.Name != "gw" {
			inherit++
		}
	}
	if inherit != o.Count {
		t.Errorf("%d take it from the folder, want %d", inherit, o.Count)
	}
	if o, err = a.ImportFolderJump(f.ID); err != nil || o != nil {
		t.Errorf("offered again: %+v %v", o, err)
	}
	if o, err = a.ImportFolderJump(""); err != nil || o != nil {
		t.Errorf("for the root: %+v %v", o, err)
	}
}
