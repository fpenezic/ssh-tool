//go:build !android && !ios

package main

import (
	"testing"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/shellssh"
	"ssh-tool/internal/store"
)

// A connection kept open is used again until a login on its way changes, and a
// new icon or note is no such change.
func TestShellRouteFollowsLogins(t *testing.T) {
	a := promptTestApp(t)
	fail := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bastion, err := a.db.CreateConnection(store.NewConnection{Name: "b1", Hostname: "b1.example.com"})
	fail(err)
	cred, err := a.db.CreateCredential(store.NewCredential{Name: "ops", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	fail(err)
	fail(a.db.SetCredentialVaultKey(cred.ID, "cred:ops"))
	fail(a.vault.Put("cred:ops", "one"))
	app1, err := a.db.CreateConnection(store.NewConnection{Name: "app1", Hostname: "app1.example.com", Overrides: store.InheritableSettings{
		AuthRef: &cred.ID, JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{ConnectionID: &bastion.ID}}}})
	fail(err)
	folder, err := a.db.CreateFolder(store.NewFolder{Name: "vms"})
	fail(err)
	fail(a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: folder.ID, Provider: "proxmox"}))
	fail(a.db.ReplaceDynamicEntries(folder.ID, []store.DynamicEntry{{ExternalID: "vm/1", Name: "vm1", Hostname: "vm1.example.com"}}))
	hosts, err := a.db.ListDynamicEntries(folder.ID)
	fail(err)

	key := func(id string) string {
		t.Helper()
		r, err := (*shellBackend)(a).Route(shellssh.Entry{ID: id})
		fail(err)
		return r.Key
	}
	vm := "dyn:" + hosts[0].ID
	icon, colour := "server", "red"
	for _, s := range []struct {
		what, id string
		changes  bool
		do       func() error
	}{
		{"nothing", app1.ID, false, func() error { return nil }},
		{"the credential's icon", app1.ID, false, func() error {
			_, err := a.db.Conn().Exec("UPDATE credential_refs SET icon_name = ?, icon_color = ?, updated_at = updated_at + 9", icon, colour)
			return err
		}},
		{"the connection's note", app1.ID, false, func() error {
			_, err := a.db.Conn().Exec("UPDATE connections SET notes = 'x', updated_at = updated_at + 9")
			return err
		}},
		{"the credential's password", app1.ID, true, func() error { return a.vault.Put("cred:ops", "two") }},
		{"a password of its own", app1.ID, true, func() error { return a.SetConnectionPassword(app1.ID, "own") }},
		{"another one", app1.ID, true, func() error { return a.SetConnectionPassword(app1.ID, "own2") }},
		{"the jump host's own", app1.ID, true, func() error { return a.SetConnectionPassword(bastion.ID, "hop") }},
		{"another one there", app1.ID, true, func() error { return a.SetConnectionPassword(bastion.ID, "hop2") }},
		{"an inventory host's", vm, true, func() error { return a.vault.Put(creds.DynPasswordAccount(folder.ID, "vm/1"), "vm") }},
		{"forgotten again", vm, true, func() error { return a.vault.DeleteStored(creds.DynPasswordAccount(folder.ID, "vm/1")) }},
	} {
		before := key(s.id)
		fail(s.do())
		if got := key(s.id) != before; got != s.changes {
			t.Errorf("%s: signs in anew %v, want %v", s.what, got, s.changes)
		}
	}
}
