package main

import (
	"context"
	"database/sql"
	"testing"

	"ssh-tool/internal/store"
)

// A catalog's connection with "" as its network goes through its bastion's
// profile; made local, by copy or by keeping it, it still does.
func TestLocalisedConnectionKeepsItsNetwork(t *testing.T) {
	ca := newCatalogApp(t)
	a := ca.a
	np, err := a.db.CreateNetworkProfile("office", `{"kind":"wireguard"}`)
	if err != nil {
		t.Fatal(err)
	}
	edge, err := a.db.CreateConnection(store.NewConnection{Name: "edge", Hostname: "edge.example.com", Overrides: store.InheritableSettings{NetworkProfileID: &np.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.WithCatalogWriter(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE connections SET catalog_state = 'removed', overrides_json =
			json_object('network_profile_id', '', 'jump_host', json_object('kind', 'chain', 'chain', json_object('hostname', '', 'connection_id', ?))) WHERE id = ?`, edge.ID, ca.connID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	via := func(id string) string {
		s, err := a.resolveAnyConnection(id)
		if err != nil {
			t.Fatal(err)
		}
		if s.NetworkProfileID == nil {
			return ""
		}
		return *s.NetworkProfileID
	}
	if via(ca.connID) != np.ID {
		t.Fatal("the catalog's connection does not go through the bastion's profile")
	}
	res, err := a.CatalogCopyToLocal("connections", ca.connID, "")
	if err != nil {
		t.Fatal(err)
	}
	if via(res.RootID) != np.ID {
		t.Error("the copy lost the network")
	}
	if err := a.CatalogKeepLocal("connections", ca.connID); err != nil {
		t.Fatal(err)
	}
	if c, _ := a.db.GetConnection(ca.connID); c.CatalogID != nil || via(ca.connID) != np.ID {
		t.Error("the kept connection lost the network")
	}
}

// A quick connect saved as a connection takes its open session along: the
// new connection's forwards start in it, and it reconnects as that one.
func TestSavedQuickConnectOwnsItsSession(t *testing.T) {
	a := oneShotTestApp(t)
	srv := startLoginServer(t, a, "ops", "pw")
	cred := dbTestCred(t, a, "ops", "pw")
	port := uint16(srv.port)
	q := store.Connection{ID: "quick:x", Name: "q", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}}
	a.quick.put(q)
	open := func(f func() (*SshConnectResult, error)) string {
		res, err := f()
		if err != nil {
			t.Fatal(err)
		}
		sess, _ := a.pool.Get(res.SessionID)
		sess.SetOnClose(func(string) {})
		t.Cleanup(func() { sess.Disconnect() })
		return res.SessionID
	}
	sid := open(func() (*SshConnectResult, error) { return a.connectQuick(q) })
	c, err := a.QuickConnectionSave(q.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	host, rport := "localhost", uint16(5432)
	f, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "local", RemoteHost: &host, RemotePort: &rport})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ForwardsStart(f.ID, sid); err != nil {
		t.Error(err)
	}
	a.forwards.StopAllForSession(sid)
	again := open(func() (*SshConnectResult, error) {
		return a.reconnectConnectCtx(context.Background(), q.ID, launchOpts{})
	})
	if got := a.sessionOwner(again, ""); got != c.ID {
		t.Errorf("reconnected as %s", got)
	}
	// Saved again from a tab that did not hear of it: the same connection.
	if c2, err := a.QuickConnectionSave(q.ID, "other"); err != nil || c2.ID != c.ID {
		t.Errorf("saved twice: %+v, %v", c2, err)
	}
	// A dial that was under way during the save ends as the saved one's.
	late := open(func() (*SshConnectResult, error) { return a.connectQuick(q) })
	if got := a.sessionOwner(late, ""); got != c.ID {
		t.Errorf("a late session belongs to %s", got)
	}
	// What the saved one is refused for, its quick id is too.
	off := true
	ov := c.Overrides
	ov.Disabled = &off
	if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
		t.Fatal(err)
	}
	if err := a.ConnectionCheckEnabled(q.ID); err == nil {
		t.Error("the check before a reconnect looked at the old quick connect")
	}
}

// A bastion without a network, or on a slot nobody bound yet, is still
// followed when it gets one. A web bookmark has no jump hosts and a typed hop
// nothing to follow: both keep "no network".
func TestLocalisedNetworkOfBookmarksAndUnboundSlots(t *testing.T) {
	for _, kind := range []string{"web", "unbound", "none", "typed"} {
		web := kind == "web" || kind == "typed" // keep their ""
		ca := newCatalogApp(t)
		a := ca.a
		np, err := a.db.CreateNetworkProfile("office", `{"kind":"wireguard"}`)
		if err != nil {
			t.Fatal(err)
		}
		net, proto := np.ID, "web"
		if kind != "web" {
			net, proto = "cat-unbound:"+ca.cat.ID+"/s9", "ssh"
		}
		if kind == "none" {
			net = ""
		}
		edge, err := a.db.CreateConnection(store.NewConnection{Name: "edge", Hostname: "edge.example.com", Overrides: store.InheritableSettings{NetworkProfileID: &net}})
		if err != nil {
			t.Fatal(err)
		}
		var hop any = edge.ID
		if kind == "typed" {
			hop = nil
		}
		if err := a.db.WithCatalogWriter(func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE connections SET protocol = ?, overrides_json =
				json_object('network_profile_id', '', 'jump_host', json_object('kind', 'chain', 'chain', json_object('hostname', 'gw.example.com', 'connection_id', ?))) WHERE id = ?`, proto, hop, ca.connID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		res, err := a.CatalogCopyToLocal("connections", ca.connID, "")
		if err != nil {
			t.Fatal(err)
		}
		c, err := a.db.GetConnection(res.RootID)
		if err != nil {
			t.Fatal(err)
		}
		got := c.Overrides.NetworkProfileID
		if web && (got == nil || *got != "") {
			t.Errorf("%s: network %v, want none", kind, got)
		}
		if !web && got != nil {
			t.Errorf("%s: the copy no longer follows its bastion: %q", kind, *got)
		}
	}
}
