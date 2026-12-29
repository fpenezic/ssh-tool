package main

import (
	"context"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

// A forward starts only in a session of its own connection: on both manual
// paths, and nothing listens after a refusal.
func TestForwardStartsOnItsOwnConnection(t *testing.T) {
	a := oneShotTestApp(t)
	srv := startLoginServer(t, a, "ops", "pw")
	cred := dbTestCred(t, a, "ops", "pw")
	port := uint16(srv.port)
	open := func(name string) (string, string) {
		c, err := a.db.CreateConnection(store.NewConnection{Name: name, Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", true, false, launchOpts{})
		if err != nil {
			t.Fatal(err)
		}
		sess, _ := a.pool.Get(res.SessionID)
		sess.SetOnClose(func(string) {})
		t.Cleanup(func() { sess.Disconnect() })
		return c.ID, res.SessionID
	}
	connA, sessA := open("a")
	_, sessB := open("b")
	host, rport := "localhost", uint16(5432)
	f, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: connA, Kind: "local", RemoteHost: &host, RemotePort: &rport})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ForwardsStart(f.ID, sessB); err == nil || !strings.Contains(err.Error(), "another connection") {
		t.Errorf("start in B's session: %v", err)
	}
	if _, err := a.ForwardsStartFreePort(f.ID, sessB); err == nil || !strings.Contains(err.Error(), "another connection") {
		t.Errorf("start on a free port in B's session: %v", err)
	}
	if n := len(a.forwards.List("")); n != 0 {
		t.Errorf("%d forwards run after the refusals", n)
	}
	if _, err := a.ForwardsStart(f.ID, sessA); err != nil {
		t.Errorf("start in its own session: %v", err)
	}
	a.forwards.StopAllForSession(sessA)
}
