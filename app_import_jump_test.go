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
	if before["web1"] != "outer.example.com gw.example.com " || before["gw"] != "outer.example.com " {
		t.Fatalf("the import is not what this test is about: %q", before)
	}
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

// Two jump hosts, each of them reached directly before: the second one stays
// that way.
func TestImportFolderJumpTwoHops(t *testing.T) {
	a := newDbTestApp(t)
	f, err := a.db.CreateFolder(store.NewFolder{Name: "Alder"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := sshconfig.Parse("Host edge\n HostName edge.example.com\nHost inner\n HostName inner.example.com\nHost web1 web2\n ProxyJump edge,inner\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sshconfig.Apply(a.db, cfg, f.ID); err != nil {
		t.Fatal(err)
	}
	o, err := a.ImportFolderJump(f.ID)
	if err != nil || o == nil || o.Jump != "edge, inner" || o.Keep != 1 || len(o.Hosts) != 2 {
		t.Fatalf("offer %+v %v", o, err)
	}
	if err := a.ImportFolderJumpTake(f.ID, o.Key); err != nil {
		t.Fatal(err)
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		s, err := resolver.ResolveConnection(a.db, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if behind := c.Name == "web1" || c.Name == "web2"; behind != (s.JumpHost != nil) {
			t.Errorf("%s: jump host %+v", c.Name, s.JumpHost)
		}
	}
	// An inventory's hosts would follow the folder without a word.
	inv, err := a.db.CreateFolder(store.NewFolder{Name: "Cloud"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = sshconfig.Parse("Host gate\nHost n1 n2\n ProxyJump gate\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sshconfig.Apply(a.db, cfg, inv.ID); err != nil {
		t.Fatal(err)
	}
	if o, err = a.ImportFolderJump(inv.ID); err != nil || o == nil {
		t.Fatalf("no offer: %v", err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: inv.ID, Provider: "proxmox"}); err != nil {
		t.Fatal(err)
	}
	if o, err = a.ImportFolderJump(inv.ID); err != nil || o != nil {
		t.Errorf("for an inventory: %+v %v", o, err)
	}
}
