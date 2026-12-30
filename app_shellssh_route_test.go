//go:build !android && !ios

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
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

// git@ on a server's own address keeps to the user's ssh, unless the server is
// set up here for git too or was switched on for the local shell.
func TestShellOwnGit(t *testing.T) {
	saved := localStateStore
	localStateStore = &localState{path: filepath.Join(t.TempDir(), "local-state.json")}
	t.Cleanup(func() { localStateStore = saved })
	if err := localStateStore.set(shellSSHKey, "true"); err != nil {
		t.Fatal(err)
	}
	a := promptTestApp(t)
	fail := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	yes, git, ops := true, "git", "ops"
	cred, err := a.db.CreateCredential(store.NewCredential{Name: "deploy", Kind: store.CredKey, StorageMode: store.StorageManaged, DefaultUsername: &git})
	fail(err)
	folder := func(name string, s store.InheritableSettings, hosts ...string) {
		f, err := a.db.CreateFolder(store.NewFolder{Name: name, Settings: s})
		fail(err)
		fail(a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "proxmox"}))
		var es []store.DynamicEntry
		for _, h := range hosts {
			es = append(es, store.DynamicEntry{ID: "id-" + h, ExternalID: h, Name: h, Hostname: h})
		}
		fail(a.db.ReplaceDynamicEntries(f.ID, es))
	}
	folder("vms", store.InheritableSettings{Username: &ops}, "vm.example.com")
	folder("on", store.InheritableSettings{ShellSSH: &yes}, "vm-on.example.com")
	folder("as git", store.InheritableSettings{Username: &git, AuthRef: &cred.ID}, "vm-git.example.com")
	folder("git without a key", store.InheritableSettings{Username: &git}, "vm-nokey.example.com")
	folder("remembered", store.InheritableSettings{}, "vm-pref.example.com")
	hosts, err := a.db.ListDynamicFolders()
	fail(err)
	for _, df := range hosts {
		fail(a.db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: df.FolderID, ExternalID: "vm-pref.example.com", Username: git, CredentialID: cred.ID}))
	}
	gone, err := a.db.CreateCredential(store.NewCredential{Name: "gone", Kind: store.CredKey, StorageMode: store.StorageManaged})
	fail(err)
	folder("with a password", store.InheritableSettings{Username: &git}, "vm-pass.example.com")
	folder("deleted since", store.InheritableSettings{Username: &git, AuthRef: &cred.ID}, "vm-gone.example.com")
	hosts, err = a.db.ListDynamicFolders()
	fail(err)
	for _, df := range hosts {
		fail(a.vault.Put(creds.DynPasswordAccount(df.FolderID, "vm-pass.example.com"), "x"))
		fail(a.db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: df.FolderID, ExternalID: "vm-gone.example.com", CredentialID: gone.ID}))
	}
	fail(a.db.DeleteCredential(gone.ID))
	no := false
	folder("one off", store.InheritableSettings{}, "vm-off.example.com", "vm-one.example.com")
	folder("one on", store.InheritableSettings{ShellSSH: &no}, "vm-only.example.com", "vm-rest.example.com")
	for id, on := range map[string]string{"vm-off.example.com": "off", "vm-one.example.com": "on", "vm-only.example.com": "on"} {
		fail(a.DynamicEntrySetShell("id-"+id, on))
	}
	above, err := a.db.CreateFolder(store.NewFolder{Name: "example.com"})
	fail(err)
	_, err = a.db.CreateConnection(store.NewConnection{Name: "infolder", FolderID: &above.ID, Hostname: "infolder.example.com"})
	fail(err)
	conn := func(name, address string, s store.InheritableSettings) {
		_, err := a.db.CreateConnection(store.NewConnection{Name: name, Hostname: address, Overrides: s})
		fail(err)
	}
	conn("Own.example.com", "own.example.com", store.InheritableSettings{})
	conn("forge", "forge.example.com", store.InheritableSettings{})
	conn("on.example.com", "on.example.com", store.InheritableSettings{ShellSSH: &yes})
	conn("cred.example.com", "cred.example.com", store.InheritableSettings{AuthRef: &cred.ID})
	es, err := (*shellBackend)(a).entries()
	fail(err)
	got, out := map[string]bool{}, map[string]bool{}
	for _, e := range es {
		got[e.Name], out[e.Name] = e.OwnGit, e.Why != ""
	}
	for name, want := range map[string]bool{"vm-off.example.com": true, "vm-one.example.com": false, "vm-only.example.com": false, "vm-rest.example.com": true, "vm.example.com": false} {
		if out[name] != want {
			t.Errorf("%s: left out %v, want %v", name, out[name], want)
		}
		if err := (*shellBackend)(a).Check(shellssh.Entry{ID: "dyn:id-" + name, Name: name}); (err != nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, want := range map[string]bool{"vm.example.com": true, "vm-on.example.com": false, "vm-git.example.com": false,
		"vm-nokey.example.com": true, "vm-pref.example.com": false, "infolder": true,
		"vm-one.example.com": false, "vm-only.example.com": false,
		"vm-pass.example.com": false, "vm-gone.example.com": false,
		"Own.example.com": true, "forge": false, "on.example.com": false, "cred.example.com": false} {
		if g, ok := got[name]; !ok || g != want {
			t.Errorf("%s: %v (listed %v), want %v", name, g, ok, want)
		}
	}
	// A lock changes none of it.
	fail(a.vault.Lock(false))
	es, err = (*shellBackend)(a).entries()
	fail(err)
	for _, e := range es {
		if e.OwnGit != got[e.Name] {
			t.Errorf("%s with the vault locked: own %v", e.Name, e.OwnGit)
		}
	}
}

func TestKeysAdvice(t *testing.T) {
	const advice = "keys in ~/.ssh"
	for _, err := range []error{fmt.Errorf("ssh handshake: %w", errPromptCancelled), errors.New("ssh: unable to authenticate, attempted methods [none publickey]")} {
		if got := withKeysAdvice(err, shellssh.Entry{Name: "app1", Address: "192.0.2.1"}); !strings.Contains(got.Error(), advice) || !strings.Contains(got.Error(), "192.0.2.1") || strings.Contains(got.Error(), "Off") || !errors.Is(got, err) {
			t.Errorf("%v", got)
		}
	}
	for id, want := range map[string]string{"x": "to Off there and type the server's address, a.example.com.", "dyn:x": "Off there"} {
		if got := withKeysAdvice(errPromptCancelled, shellssh.Entry{ID: id, Name: "a.example.com", Address: "a.example.com"}); !strings.Contains(got.Error(), want) {
			t.Errorf("%v", got)
		}
	}
	if got := withKeysAdvice(errPromptCancelled, shellssh.Entry{ID: "dyn:x", Name: "web", Address: "192.0.2.1"}); !strings.Contains(got.Error(), "Off there, when") || !strings.Contains(got.Error(), "192.0.2.1") {
		t.Errorf("of a followed config: %v", got)
	}
	if err := errors.New("i/o timeout"); withKeysAdvice(err, shellssh.Entry{}) != err {
		t.Error("advice for a server that did not answer")
	}
}
