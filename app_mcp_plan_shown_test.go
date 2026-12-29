package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

func planTestApp(t *testing.T) *App {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	a.mcp.manageStore = true
	return a
}

// commitNow writes the staged plan as an approved commit does.
func commitNow(t *testing.T, a *App) error {
	t.Helper()
	p := a.getOrInitPlan()
	if err := a.validatePlanRefs(p); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { _, err := a.writePlan(p); done <- err }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the write does not end")
		return nil
	}
}

// An edit of the icon alone, or of its colour, is written and keeps the other.
func TestPlanIconEditCommits(t *testing.T) {
	a := planTestApp(t)
	c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	icon, color := "database", "red"
	for _, in := range []editConnInput{{ConnID: c.ID, Icon: &icon}, {ConnID: c.ID, IconColor: &color}} {
		a.mcp.plan = nil
		if err := a.planEditConnection(in); err != nil {
			t.Fatal(err)
		}
		if err := commitNow(t, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.db.ListFolders(); err != nil {
		t.Fatal(err)
	}
	if c, _ = a.db.GetConnection(c.ID); strDeref(c.IconName, "") != icon || strDeref(c.IconColor, "") != color {
		t.Errorf("icon %v colour %v", c.IconName, c.IconColor)
	}
}

func TestPlanBookmarksOfExistingForward(t *testing.T) {
	a := planTestApp(t)
	on := true
	conn := func(name string, ov store.InheritableSettings) (string, string) {
		c, err := a.db.CreateConnection(store.NewConnection{Name: name, Hostname: name + ".example.com", Overrides: ov})
		if err != nil {
			t.Fatal(err)
		}
		f, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "dynamic", Description: "socks"})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.db.SetPortForwardBookmarks(f.ID, []store.ProxyBookmark{{Name: "wiki", URL: "http://wiki.example.com", InTree: true}}); err != nil {
			t.Fatal(err)
		}
		return c.ID, f.ID
	}
	id, fw := conn("web", store.InheritableSettings{})
	_, secret := conn("vault", store.InheritableSettings{Sensitive: &on})
	_, off := conn("parked", store.InheritableSettings{Disabled: &on})
	for _, f := range []string{secret, off} {
		if err := a.planSetBookmarks(f, nil); !errors.Is(err, errSensitiveConn) {
			t.Errorf("off limits: %v", err)
		}
	}
	if err := a.planSetBookmarks("nope", nil); err == nil || !strings.Contains(err.Error(), "tmp:") {
		t.Errorf("unknown forward: %v", err)
	}
	if err := a.planSetBookmarks(fw, []store.ProxyBookmark{{Name: "wiki", URL: "http://wiki.example.com"}, {Name: "x", URL: "http://x.example.com"}}); err != nil {
		t.Fatal(err)
	}
	pv := a.buildPlanPreview(a.getOrInitPlan())
	if len(pv.Edits) != 1 || !strings.Contains(pv.Edits[0].Target, "web") || !strings.Contains(pv.Edits[0].Changes[0], "http://x.example.com") {
		t.Fatalf("preview %+v", pv.Edits)
	}
	if err := commitNow(t, a); err != nil {
		t.Fatal(err)
	}
	if f, _ := a.db.GetPortForward(fw); len(f.Bookmarks) != 2 || !f.Bookmarks[0].InTree || f.Bookmarks[1].InTree {
		t.Errorf("written %+v", f.Bookmarks)
	}
	// Marked while the approval was open.
	a.mcp.plan = nil
	if err := a.planSetBookmarks(fw, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: id, Overrides: &store.InheritableSettings{Sensitive: &on}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.writePlan(a.getOrInitPlan()); !errors.Is(err, errSensitiveConn) {
		t.Errorf("marked meanwhile: %v", err)
	}
}

// An icon and its colour set together are both in the approval.
func TestPlanPreviewShowsIconAndColour(t *testing.T) {
	a := planTestApp(t)
	c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	icon, color := "database", "red"
	if err := a.planEditConnection(editConnInput{ConnID: c.ID, Icon: &icon, IconColor: &color}); err != nil {
		t.Fatal(err)
	}
	pv := a.buildPlanPreview(a.getOrInitPlan())
	if s := strings.Join(pv.Edits[0].Changes, "\n"); !strings.Contains(s, icon) || !strings.Contains(s, color) {
		t.Errorf("%s", s)
	}
}

// The approval names the port of a bastion and where a remote forward listens.
func TestPlanPreviewShowsPortsAndListener(t *testing.T) {
	a := planTestApp(t)
	c, err := a.planAddConnection(planConnInput{Name: "app", Host: "app.example.com", JumpHost: "gw.example.com", JumpPort: 2222})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.planAddForward("tmp:"+c, "remote", "0.0.0.0", 18080, "localhost", 80, false, ""); err != nil {
		t.Fatal(err)
	}
	pv := a.buildPlanPreview(a.getOrInitPlan())
	pc := pv.Connections[0]
	if !strings.Contains(pc.Via, "gw.example.com:2222") {
		t.Errorf("via %q", pc.Via)
	}
	if d := pc.Forwards[0].Detail; !strings.Contains(d, "0.0.0.0:18080") || !strings.Contains(d, "localhost:80") {
		t.Errorf("forward %q", d)
	}
	if !strings.Contains(strings.Join(pv.Warnings, "\n"), "other machines") {
		t.Errorf("warnings %q", pv.Warnings)
	}
}

// No way to a jump host that is off limits: by any spelling of an inventory
// host, or through a bastion that itself hops through one.
func TestPlanJumpOffLimits(t *testing.T) {
	a := planTestApp(t)
	was := resolver.DynamicHostLookup
	resolver.DynamicHostLookup = a.dynamicHostForRef
	defer func() { resolver.DynamicHostLookup = was }()
	on := true
	hosts := func(name string, s store.InheritableSettings) string {
		f, err := a.db.CreateFolder(store.NewFolder{Name: name, Settings: s})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "hetzner"}); err != nil {
			t.Fatal(err)
		}
		if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: "e-" + name, ExternalID: "42", Name: "gw", Hostname: "gw.example.com"}}); err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	open, secret := hosts("open", store.InheritableSettings{}), hosts("secret", store.InheritableSettings{Sensitive: &on})
	vault, err := a.db.CreateConnection(store.NewConnection{Name: "vault", Hostname: "v.example.com", Overrides: store.InheritableSettings{Disabled: &on}})
	if err != nil {
		t.Fatal(err)
	}
	through, err := a.db.CreateConnection(store.NewConnection{Name: "gw2", Hostname: "g.example.com", Overrides: store.InheritableSettings{JumpHost: jumpConnOverride(vault.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"dyn:e-secret", "dyn:" + secret + ":e-secret", "dyn:" + secret + "/42", "dyn:" + secret + "/gone", vault.ID, through.ID} {
		if _, err := a.planAddConnection(planConnInput{Name: "x", Host: "app.example.com", JumpConnection: ref}); !errors.Is(err, errSensitiveConn) {
			t.Errorf("%s: %v", ref, err)
		}
	}
	if _, err := a.planAddConnection(planConnInput{Name: "x", Host: "app.example.com", JumpConnection: "dyn:" + open + "/42"}); err != nil {
		t.Errorf("an open host: %v", err)
	}
}

// Nothing is put into a folder that is off limits.
func TestPlanFolderOffLimits(t *testing.T) {
	a := planTestApp(t)
	on := true
	f, err := a.db.CreateFolder(store.NewFolder{Name: "prod", Settings: store.InheritableSettings{Sensitive: &on}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	in := planRef{Existing: f.ID}
	for name, p := range map[string]*mcpPlan{
		"new connection": {conns: []planConn{{TempID: "a", Name: "x", Host: "h", Folder: in}}},
		"new folder":     {folders: []planFolder{{TempID: "b", Name: "x", Parent: in}}},
		"moved":          {editConns: []planEditConn{{ConnID: c.ID, Folder: &in}}},
	} {
		if err := a.validatePlanRefs(p); !errors.Is(err, errSensitiveFolder) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
