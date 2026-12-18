package main

import (
	"encoding/json"
	"testing"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// doRaw is a droplet as the DigitalOcean provider stores it in Raw.
func doRaw(pub, priv string) json.RawMessage {
	var nets []map[string]string
	if pub != "" {
		nets = append(nets, map[string]string{"ip_address": pub, "type": "public"})
	}
	if priv != "" {
		nets = append(nets, map[string]string{"ip_address": priv, "type": "private"})
	}
	b, _ := json.Marshal(map[string]any{"networks": map[string]any{"v4": nets}})
	return b
}

// A DigitalOcean folder with a bastion (public + private), a private-only
// monitoring box and a public web server. hostname_source "auto" gave each
// entry the address the provider picked.
func newBastionFolder(t *testing.T, a *App, cfg map[string]any) (string, map[string]*store.DynamicEntry) {
	t.Helper()
	user := "ops"
	folder, err := a.db.CreateFolder(store.NewFolder{Name: "do", Settings: store.InheritableSettings{Username: &user}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: folder.ID, Provider: "digitalocean", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	rows := []store.DynamicEntry{
		{ID: "e-bastion", FolderID: folder.ID, ExternalID: "droplet:1", Name: "bastion", Hostname: "203.0.113.10", Raw: doRaw("203.0.113.10", "10.10.0.2")},
		{ID: "e-mon", FolderID: folder.ID, ExternalID: "droplet:2", Name: "monitoring", Hostname: "10.10.0.3", Raw: doRaw("", "10.10.0.3")},
		{ID: "e-web", FolderID: folder.ID, ExternalID: "droplet:3", Name: "web", Hostname: "203.0.113.11", Raw: doRaw("203.0.113.11", "10.10.0.4")},
	}
	if err := a.db.ReplaceDynamicEntries(folder.ID, rows); err != nil {
		t.Fatal(err)
	}
	byName := map[string]*store.DynamicEntry{}
	for i := range rows {
		e, err := a.db.GetDynamicEntry(rows[i].ID)
		if err != nil || e == nil {
			t.Fatal(err)
		}
		byName[e.Name] = e
	}
	return folder.ID, byName
}

func resolveDyn(t *testing.T, a *App, e *store.DynamicEntry) store.ResolvedSettings {
	t.Helper()
	folders, err := a.db.ListFolders()
	if err != nil {
		t.Fatal(err)
	}
	return resolver.ResolveWith(a.dynamicConnectionFor(e, ""), folders)
}

func TestBastionRoutesPrivateOnlyHosts(t *testing.T) {
	a := newResolveTestApp(t)
	cred, err := a.db.CreateCredential(store.NewCredential{
		Name: "bastion login", Kind: store.CredPassword, StorageMode: store.StorageManaged,
		DefaultUsername: strPtr("jump"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, e := newBastionFolder(t, a, map[string]any{
		"bastion_external_id":   "droplet:1",
		"bastion_name":          "bastion",
		"bastion_credential_id": cred.ID,
	})

	mon := resolveDyn(t, a, e["monitoring"])
	if mon.Hostname != "10.10.0.3" || mon.JumpHost == nil {
		t.Fatalf("monitoring: host %q jump %+v", mon.Hostname, mon.JumpHost)
	}
	if mon.JumpHost.Hostname != "203.0.113.10" || mon.JumpHost.AuthRef == nil || *mon.JumpHost.AuthRef != cred.ID ||
		mon.JumpHost.Username == nil || *mon.JumpHost.Username != "jump" {
		t.Fatalf("monitoring hop: %+v", mon.JumpHost)
	}
	if mon.Username == nil || *mon.Username != "ops" || mon.AuthRef != nil {
		t.Fatal("private host must keep the folder's login, not the bastion's")
	}

	if web := resolveDyn(t, a, e["web"]); web.JumpHost != nil || web.Hostname != "203.0.113.11" {
		t.Fatalf("public host must dial directly: %+v", web)
	}

	b := resolveDyn(t, a, e["bastion"])
	if b.JumpHost != nil || b.AuthRef == nil || *b.AuthRef != cred.ID {
		t.Fatalf("bastion: direct with its own credential, got %+v", b)
	}
}

// Without a bastion credential the hop inherits the target's login - the
// "same login everywhere" case.
func TestBastionWithoutOwnCredential(t *testing.T) {
	a := newResolveTestApp(t)
	_, e := newBastionFolder(t, a, map[string]any{"bastion_external_id": "droplet:1"})
	mon := resolveDyn(t, a, e["monitoring"])
	if mon.JumpHost == nil || mon.JumpHost.AuthRef != nil || mon.JumpHost.Username != nil {
		t.Fatalf("hop should carry only the address: %+v", mon.JumpHost)
	}
}

// A bastion rebuilt under a new id is still found by name.
func TestBastionFoundByNameAfterRebuild(t *testing.T) {
	a := newResolveTestApp(t)
	_, e := newBastionFolder(t, a, map[string]any{"bastion_external_id": "droplet:999", "bastion_name": "bastion"})
	if mon := resolveDyn(t, a, e["monitoring"]); mon.JumpHost == nil || mon.JumpHost.Hostname != "203.0.113.10" {
		t.Fatalf("monitoring: %+v", mon.JumpHost)
	}
}

func TestNoBastionConfiguredLeavesEntriesAlone(t *testing.T) {
	a := newResolveTestApp(t)
	_, e := newBastionFolder(t, a, map[string]any{})
	if mon := resolveDyn(t, a, e["monitoring"]); mon.JumpHost != nil {
		t.Fatalf("no bastion configured, got jump %+v", mon.JumpHost)
	}
}

func strPtr(s string) *string { return &s }

// A bastion linked to a saved connection is no longer cached; the private
// hosts hop through that connection instead of dialling directly.
func TestBastionLinkedToConnection(t *testing.T) {
	for _, tc := range []struct{ name, id, byName string }{
		{"by id", "droplet:1", ""},
		{"by name", "droplet:999", "bastion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newResolveTestApp(t)
			fid, e := newBastionFolder(t, a, map[string]any{"bastion_external_id": tc.id, "bastion_name": tc.byName})
			conn, err := a.db.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.LinkDynamicEntry(fid, "droplet:1", "bastion", conn.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.db.DeleteCachedDynamicEntry(fid, "droplet:1"); err != nil {
				t.Fatal(err)
			}
			mon := resolveDyn(t, a, e["monitoring"])
			if mon.Hostname != "10.10.0.3" || mon.JumpHost == nil || mon.JumpHost.ConnectionID == nil || *mon.JumpHost.ConnectionID != conn.ID {
				t.Fatalf("monitoring: host %q jump %+v", mon.Hostname, mon.JumpHost)
			}
			// The connect path expands the reference to the saved connection.
			folders, _ := a.db.ListFolders()
			full, err := resolver.ResolveWithRefs(a.db, a.dynamicConnectionFor(e["monitoring"], ""), folders)
			if err != nil || full.Hostname != "10.10.0.3" || full.JumpHost == nil || full.JumpHost.Hostname != "bastion.example.com" {
				t.Fatalf("expanded: err %v host %q jump %+v", err, full.Hostname, full.JumpHost)
			}
			if web := resolveDyn(t, a, e["web"]); web.JumpHost != nil {
				t.Fatalf("public host must dial directly: %+v", web.JumpHost)
			}
		})
	}
}

// The linked bastion's exact id wins over a cached host that only shares
// its name.
func TestLinkedBastionBeatsNameTwin(t *testing.T) {
	a := newResolveTestApp(t)
	fid, e := newBastionFolder(t, a, map[string]any{"bastion_external_id": "droplet:1", "bastion_name": "bastion"})
	twin := store.DynamicEntry{ID: "e-twin", FolderID: fid, ExternalID: "droplet:4", Name: "bastion", Hostname: "203.0.113.20", Raw: doRaw("203.0.113.20", "10.10.0.5")}
	all, _ := a.db.ListDynamicEntries(fid)
	if err := a.db.ReplaceDynamicEntries(fid, append(all, twin)); err != nil {
		t.Fatal(err)
	}
	conn, err := a.db.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.LinkDynamicEntry(fid, "droplet:1", "bastion", conn.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.DeleteCachedDynamicEntry(fid, "droplet:1"); err != nil {
		t.Fatal(err)
	}
	mon := resolveDyn(t, a, e["monitoring"])
	if mon.JumpHost == nil || mon.JumpHost.ConnectionID == nil || *mon.JumpHost.ConnectionID != conn.ID {
		t.Fatalf("monitoring hop: %+v", mon.JumpHost)
	}
}

// A linked bastion whose cached row came back (a refresh that read the
// links before the link) still routes through the saved connection.
func TestLinkedBastionWithCachedRowStillUsesTheLink(t *testing.T) {
	for _, tc := range []struct{ name, id, byName string }{
		{"by id", "droplet:1", ""},
		{"by name", "droplet:999", "bastion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newResolveTestApp(t)
			cred, err := a.db.CreateCredential(store.NewCredential{Name: "bastion login", Kind: store.CredPassword, StorageMode: store.StorageManaged})
			if err != nil {
				t.Fatal(err)
			}
			fid, e := newBastionFolder(t, a, map[string]any{"bastion_external_id": tc.id, "bastion_name": tc.byName, "bastion_credential_id": cred.ID})
			conn, err := a.db.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.LinkDynamicEntry(fid, "droplet:1", "bastion", conn.ID); err != nil {
				t.Fatal(err)
			}
			mon := resolveDyn(t, a, e["monitoring"])
			if mon.JumpHost == nil || mon.JumpHost.ConnectionID == nil || *mon.JumpHost.ConnectionID != conn.ID {
				t.Fatalf("monitoring hop: %+v", mon.JumpHost)
			}
			// The bastion's own row dials directly, never through itself.
			// with its own bastion login, as before the link.
			if b := resolveDyn(t, a, e["bastion"]); b.JumpHost != nil || b.AuthRef == nil || *b.AuthRef != cred.ID {
				t.Fatalf("bastion: jump %+v auth %v", b.JumpHost, b.AuthRef)
			}
		})
	}
}

// A linked host is not pinned as well (its cached row can be back).
func TestPinRefusesALinkedHost(t *testing.T) {
	a := newResolveTestApp(t)
	fid, e := newBastionFolder(t, a, map[string]any{})
	conn, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.LinkDynamicEntry(fid, "droplet:3", "web", conn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PinDynamicEntry(PinDynamicEntryInput{FolderID: fid, EntryID: e["web"].ID}); err == nil {
		t.Fatal("pinned a linked host")
	}
	if pinned, err := a.db.PinnedConnectionFor(fid, "droplet:3"); err != nil || pinned != "" {
		t.Fatalf("pin written: %q %v", pinned, err)
	}
}

// A dormant link (its connection gone, as a catalog record removed for a
// while) does not block a pin, and the pin removes it so the record coming
// back cannot take the host over.
func TestPinSupersedesADormantLink(t *testing.T) {
	a := newResolveTestApp(t)
	fid, e := newBastionFolder(t, a, map[string]any{})
	conn, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.LinkDynamicEntry(fid, "droplet:3", "web", conn.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.DeleteConnection(conn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PinDynamicEntry(PinDynamicEntryInput{FolderID: fid, EntryID: e["web"].ID}); err != nil {
		t.Fatalf("pin over a dormant link: %v", err)
	}
	links, err := a.db.ListDynamicEntryLinks()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if l.FolderID == fid && l.ExternalID == "droplet:3" {
			t.Fatalf("dormant link kept: %+v", l)
		}
	}
}
