package main

import (
	"encoding/json"
	"testing"

	"ssh-tool/internal/store"
)

// A disabled connection, a connection under a disabled folder and a
// disabled inventory host cannot be opened; a connection that opts out of
// its folder's flag can.
func TestDisabledRefusesConnect(t *testing.T) {
	a := newResolveTestApp(t)
	yes, no := true, false

	parked, _ := a.db.CreateFolder(store.NewFolder{Name: "parked", Settings: store.InheritableSettings{Disabled: &yes}})
	own, _ := a.db.CreateConnection(store.NewConnection{Name: "old", Hostname: "old.example.com",
		Overrides: store.InheritableSettings{Disabled: &yes}})
	under, _ := a.db.CreateConnection(store.NewConnection{Name: "under", Hostname: "under.example.com", FolderID: &parked.ID})
	optOut, _ := a.db.CreateConnection(store.NewConnection{Name: "still-used", Hostname: "used.example.com", FolderID: &parked.ID,
		Overrides: store.InheritableSettings{Disabled: &no}})

	for name, id := range map[string]string{"own flag": own.ID, "folder flag": under.ID} {
		if _, err := a.SshConnect(id); err != errConnectionDisabled {
			t.Errorf("%s: connect err = %v, want errConnectionDisabled", name, err)
		}
		if err := a.tunnelStart(id, false); err != errConnectionDisabled {
			t.Errorf("%s: tunnel err = %v", name, err)
		}
		if _, err := a.KafkaOpen(id); err != errConnectionDisabled {
			t.Errorf("%s: kafka err = %v", name, err)
		}
		if _, err := a.VncOpenPinnedProxmox(id); err != errConnectionDisabled {
			t.Errorf("%s: pinned proxmox console err = %v", name, err)
		}
	}
	if s, err := a.resolveAnyConnection(optOut.ID); err != nil || s.Disabled {
		t.Errorf("opted-out connection resolves disabled: %+v %v", s, err)
	}

	// Batch runs report the host without dialing it.
	for _, h := range a.batchHosts([]string{own.ID, optOut.ID}) {
		switch h.ConnectionID {
		case own.ID:
			if h.Refused == "" {
				t.Error("batch would dial a disabled connection")
			}
		case optOut.ID:
			if h.Refused != "" {
				t.Errorf("batch refused an enabled connection: %s", h.Refused)
			}
		}
	}
}

// Disabling an inventory host keeps its remembered login, survives being
// toggled, refuses a connect and shows on the listed entry.
func TestDisabledDynamicEntry(t *testing.T) {
	a := newResolveTestApp(t)
	inv, _ := a.db.CreateFolder(store.NewFolder{Name: "proxmox"})
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: inv.ID, Provider: "proxmox", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(inv.ID, []store.DynamicEntry{
		{ID: "entry-1", FolderID: inv.ID, ExternalID: "vm/100", Name: "web-01", Hostname: "10.0.0.5", Kind: "guest_vm", Raw: json.RawMessage(`{}`)},
		{ID: "entry-2", FolderID: inv.ID, ExternalID: "vm/101", Name: "web-02", Hostname: "10.0.0.6", Kind: "guest_vm", Raw: json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicEntryPrefSet("entry-1", "deploy", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicEntrySetDisabled("entry-1", true); err != nil {
		t.Fatal(err)
	}
	entries, _ := a.db.ListDynamicEntries(inv.ID)
	for _, e := range entries {
		if e.Disabled != (e.ID == "entry-1") {
			t.Errorf("%s listed disabled = %v", e.Name, e.Disabled)
		}
	}
	if _, err := a.SshConnectDynamic(inv.ID, "entry-1"); err != errConnectionDisabled {
		t.Errorf("connect err = %v", err)
	}
	if _, err := a.VncOpenProxmox(inv.ID, "entry-1"); err != errConnectionDisabled {
		t.Errorf("proxmox console err = %v", err)
	}
	// Reconnect asks first, folder entries loaded in the UI or not.
	if err := a.ConnectionCheckEnabled("dyn:entry-1"); err != errConnectionDisabled {
		t.Errorf("check of the disabled host: err = %v", err)
	}
	if err := a.ConnectionCheckEnabled("dyn:entry-2"); err != nil {
		t.Errorf("check of the enabled host: err = %v", err)
	}
	// A quick connect is not in the store: it passes while App.quick
	// still holds it, as SshReopen would reopen it.
	a.quick.put(store.Connection{ID: "quick:test", Name: "quick", Hostname: "quick.example.com"})
	if err := a.ConnectionCheckEnabled("quick:test"); err != nil {
		t.Errorf("check of a quick connect: err = %v", err)
	}
	if err := a.ConnectionCheckEnabled("quick:gone"); err == nil {
		t.Errorf("check of a forgotten quick connect passed")
	}
	// One opened in a folder that has been disabled since is refused.
	on := true
	parked, err := a.db.CreateFolder(store.NewFolder{Name: "parked", Settings: store.InheritableSettings{Disabled: &on}})
	if err != nil {
		t.Fatal(err)
	}
	a.quick.put(store.Connection{ID: "quick:parked", Name: "parked", Hostname: "parked.example.com", FolderID: &parked.ID})
	if err := a.ConnectionCheckEnabled("quick:parked"); err != errConnectionDisabled {
		t.Errorf("check of a quick connect under a disabled folder: err = %v", err)
	}
	// A host under a disabled inventory folder is refused the console too.
	yes := true
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: inv.ID, Settings: &store.InheritableSettings{Disabled: &yes}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.VncOpenProxmox(inv.ID, "entry-2"); err != errConnectionDisabled {
		t.Errorf("proxmox console under a disabled folder: err = %v", err)
	}
	if err := a.ConnectionCheckEnabled("dyn:entry-2"); err != errConnectionDisabled {
		t.Errorf("check under a disabled folder: err = %v", err)
	}
	// A jump chain naming a deleted connection fails the connect before
	// the saved password is read (the test app has no vault to read).
	gone := "deleted-bastion"
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: inv.ID, Settings: &store.InheritableSettings{
		Disabled: &yes,
		JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{Hostname: "bastion.example.com", ConnectionID: &gone}},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SshConnectDynamic(inv.ID, "entry-2"); err == nil {
		t.Errorf("connect through a deleted bastion succeeded")
	}
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: inv.ID, Settings: &store.InheritableSettings{}}); err != nil {
		t.Fatal(err)
	}
	// A later username edit leaves the host disabled.
	if err := a.DynamicEntryPrefSet("entry-1", "", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.db.GetDynamicEntryPref(inv.ID, "vm/100"); p == nil || !p.Disabled {
		t.Fatalf("clearing the login dropped the disabled flag: %+v", p)
	}
	// Enabling it with nothing else remembered forgets the row.
	if err := a.DynamicEntrySetDisabled("entry-1", false); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.db.GetDynamicEntryPref(inv.ID, "vm/100"); p != nil {
		t.Fatalf("enabled host left a row: %+v", p)
	}
	if e, _ := a.db.GetDynamicEntry("entry-1"); e == nil || e.Disabled {
		t.Fatalf("entry still disabled: %+v", e)
	}
}

// The LLM neither lists nor opens a disabled host, cannot route through
// one, cannot change it (and so cannot enable it again), and folder facts
// leave it out without naming it.
func TestDisabledHiddenFromLLM(t *testing.T) {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	a.mcp.manageStore = true
	yes := true

	lab, _ := a.db.CreateFolder(store.NewFolder{Name: "lab"})
	parked, _ := a.db.CreateFolder(store.NewFolder{Name: "parked", ParentID: &lab.ID,
		Settings: store.InheritableSettings{Disabled: &yes}})
	off, _ := a.db.CreateConnection(store.NewConnection{Name: "old-bastion", Hostname: "old.example.com", FolderID: &lab.ID,
		Overrides: store.InheritableSettings{Disabled: &yes}})
	under, _ := a.db.CreateConnection(store.NewConnection{Name: "under", Hostname: "under.example.com", FolderID: &parked.ID})
	behind, _ := a.db.CreateConnection(store.NewConnection{Name: "behind", Hostname: "behind.example.com", FolderID: &lab.ID,
		Overrides: store.InheritableSettings{JumpHost: &store.JumpHostOverride{Kind: "chain",
			Chain: &store.JumpHostSpec{ConnectionID: &off.ID}}}})
	plain, _ := a.db.CreateConnection(store.NewConnection{Name: "plain", Hostname: "plain.example.com", FolderID: &lab.ID})

	list, err := a.mcpListConnections("")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range list {
		seen[c.ConnectionID] = true
	}
	if seen[off.ID] || seen[under.ID] {
		t.Errorf("disabled connection listed: %+v", list)
	}
	if !seen[plain.ID] || !seen[behind.ID] {
		t.Errorf("enabled connection missing: %+v", list)
	}
	if err := a.llmSensitiveRefusal(off.ID); err != errSensitiveTarget {
		t.Errorf("open disabled: err = %v", err)
	}
	if err := a.llmSensitiveRefusal(under.ID); err != errSensitiveTarget {
		t.Errorf("open under disabled folder: err = %v", err)
	}
	if err := a.llmSensitiveRefusal(behind.ID); err != errSensitiveChain {
		t.Errorf("hop through disabled bastion: err = %v", err)
	}
	host := "evil.example.com"
	if err := a.planEditConnection(editConnInput{ConnID: off.ID, Host: &host}); err != errSensitiveConn {
		t.Errorf("edit disabled: err = %v", err)
	}
	if err := a.planSetFolderSettings(parked.ID, folderSettingsInput{ColorTag: "red"}); err != errSensitiveFolder {
		t.Errorf("settings on disabled folder: err = %v", err)
	}
	hosts, skipped, err := a.folderFactHosts(lab.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		if h.ID == off.ID || h.ID == under.ID {
			t.Errorf("facts took disabled host %s", h.Name)
		}
	}
	for _, s := range skipped {
		if s == "old-bastion: marked sensitive or disabled" || s == "under: marked sensitive or disabled" {
			t.Errorf("facts named a disabled host: %s", s)
		}
	}
}

// A disabled inventory host stays out of the LLM listing; its neighbours
// do not.
func TestDisabledDynamicEntryHiddenFromLLM(t *testing.T) {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	inv, _ := a.db.CreateFolder(store.NewFolder{Name: "proxmox"})
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: inv.ID, Provider: "proxmox", Config: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(inv.ID, []store.DynamicEntry{
		{ID: "entry-1", FolderID: inv.ID, ExternalID: "vm/100", Name: "web-01", Hostname: "10.0.0.5", Kind: "guest_vm", Raw: json.RawMessage(`{}`)},
		{ID: "entry-2", FolderID: inv.ID, ExternalID: "vm/101", Name: "web-02", Hostname: "10.0.0.6", Kind: "guest_vm", Raw: json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.DynamicEntrySetDisabled("entry-1", true); err != nil {
		t.Fatal(err)
	}
	list, _ := a.mcpListConnections("")
	names := map[string]bool{}
	for _, c := range list {
		names[c.Name] = true
	}
	if names["web-01"] || !names["web-02"] {
		t.Errorf("listing = %+v", list)
	}
	if err := a.llmSensitiveRefusal("dyn:entry-1"); err != errSensitiveTarget {
		t.Errorf("open: err = %v", err)
	}
	if hosts, _, _ := a.folderFactHosts(inv.ID); len(hosts) != 1 || hosts[0].Name != "web-02" {
		t.Errorf("folder facts took %+v", hosts)
	}
}
