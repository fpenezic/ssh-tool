package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/recorder"
	"ssh-tool/internal/store"
)

// refusingServer lets anybody in, then answers the shell with a line and closes.
// login runs before it lets somebody in.
func refusingServer(t *testing.T, a *App, login func(), drop ...bool) int {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := gossh.NewSignerFromKey(priv)
	cfg := &gossh.ServerConfig{PasswordCallback: func(gossh.ConnMetadata, []byte) (*gossh.Permissions, error) {
		login()
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := gossh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go gossh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rq, _ := nc.Accept()
					go func() {
						for r := range rq {
							_ = r.Reply(true, nil)
							if r.Type == "shell" {
								if len(drop) > 0 {
									_ = c.Close()
									return
								}
								_, _ = ch.Write([]byte("This account is not available.\r\n"))
								_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ C uint32 }{1}))
								_ = ch.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	key := signer.PublicKey()
	if err := a.db.UpsertKnownHost("127.0.0.1", port, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()), gossh.FingerprintSHA256(key)); err != nil {
		t.Fatal(err)
	}
	return port
}

func sessionEndApp(t *testing.T) *App {
	a := oneShotTestApp(t)
	a.recorder = recorder.NewManager()
	a.mcp = newMcpState()
	a.reconnects = map[string]chan struct{}{}
	a.reconnectForwards = map[string][]string{}
	return a
}

// A server that refuses the shell says why and closes, before the tab is there:
// the tab can still ask what it said, and the dead session is not in the pool.
func TestSessionThatEndsBeforeItsTab(t *testing.T) {
	a := sessionEndApp(t)
	port := uint16(refusingServer(t, a, func() {}))
	cred := dbTestCred(t, a, "u", "p")
	c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}})
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		res, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", false, false, launchOpts{})
		if err != nil {
			t.Fatal(err)
		}
		booked := func() bool {
			a.metaMu.Lock()
			defer a.metaMu.Unlock()
			_, ok := a.sessionMeta[res.SessionID]
			return ok
		}
		for end := time.Now().Add(5 * time.Second); a.SshEndedState(res.SessionID) == nil || booked(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("nobody knows that it ended")
			}
		}
		if st := a.SshEndedState(res.SessionID); st.State != "disconnected" || !strings.Contains(st.Reason, "exit 1") || st.Clean {
			t.Errorf("%+v", st)
		}
		snap, _ := a.SshGetScrollback(res.SessionID)
		out, _ := base64.StdEncoding.DecodeString(snap.B64)
		if !strings.Contains(string(out), "not available") || snap.Ended == nil {
			t.Errorf("output %q, ended %v", out, snap.Ended)
		}
		if _, ok := a.pool.Get(res.SessionID); ok {
			t.Error("the dead session is in the pool")
		}
	}
}

// A connection deleted while it logs in gives an error and no session.
func TestConnectionDeletedWhileItConnects(t *testing.T) {
	a := sessionEndApp(t)
	var id string
	port := uint16(refusingServer(t, a, func() { _ = a.db.DeleteConnection(id) }))
	cred := dbTestCred(t, a, "u", "p")
	for _, tunnel := range []bool{false, true} {
		c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}})
		if err != nil {
			t.Fatal(err)
		}
		id = c.ID
		if _, err := a.sshConnectWith(context.Background(), id, "", "", "", tunnel, false, launchOpts{}); err == nil || !strings.Contains(err.Error(), "deleted") {
			t.Errorf("tunnel %v: %v", tunnel, err)
		}
		if n := len(a.pool.IDs()); n != 0 {
			t.Errorf("tunnel %v: %d sessions left", tunnel, n)
		}
	}
}

// Closing the tab of a session that is being reconnected ends the retries, also
// when the new session is just up.
func TestClosingATabEndsItsReconnect(t *testing.T) {
	a := sessionEndApp(t)
	srv := startLoginServer(t, a, "u", "p")
	port := uint16(srv.port)
	cred := dbTestCred(t, a, "u", "p")
	c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}})
	if err != nil {
		t.Fatal(err)
	}
	// While it waits.
	a.spawnReconnect("old", c.ID, "", "", 0)
	if err := a.SshDisconnect("old"); err != nil {
		t.Fatal(err)
	}
	a.reconnectMu.Lock()
	left := len(a.reconnects)
	a.reconnectMu.Unlock()
	if left != 0 {
		t.Error("the retries go on")
	}
	// Cancelled too late to stop the login: runReconnect was not told.
	a.runReconnect("gone", c.ID, "", "", 0, make(chan struct{}))
	if n := len(a.pool.IDs()); n != 0 {
		t.Errorf("%d sessions nobody has a tab for", n)
	}
	// Not cancelled: it stays.
	cancel := make(chan struct{})
	a.reconnectMu.Lock()
	a.reconnects["kept"] = cancel
	a.reconnectMu.Unlock()
	a.runReconnect("kept", c.ID, "", "", 0, cancel)
	if n := len(a.pool.IDs()); n != 1 {
		t.Errorf("%d sessions after a reconnect", n)
	}
	// Closed before the tab heard of the new session: it knows the old id only.
	_ = a.SshDisconnect("kept")
	if n := len(a.pool.IDs()); n != 0 {
		t.Errorf("%d sessions after the tab was closed", n)
	}
	// Closed while the close hook runs, which starts the retries last.
	_ = a.SshDisconnect("hook")
	a.spawnReconnect("hook", c.ID, "", "", 0)
	a.reconnectMu.Lock()
	defer a.reconnectMu.Unlock()
	if len(a.reconnects) != 0 {
		t.Error("retries for a closed tab")
	}
}

// Attempts that did not get in are not held against the session that did.
func TestReconnectAfterALongOutageStartsAnew(t *testing.T) {
	a := sessionEndApp(t)
	if err := a.db.SetSetting("reconnect_max_attempts", "2"); err != nil {
		t.Fatal(err)
	}
	var logins atomic.Int32
	port := uint16(refusingServer(t, a, func() { logins.Add(1) }, true))
	cred := dbTestCred(t, a, "u", "p")
	yes := true
	c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred, AutoReconnect: &yes}})
	if err != nil {
		t.Fatal(err)
	}
	// Gets in on the last attempt, and is dropped: one more try, as after any
	// session that did not last.
	ctx := withTries(context.Background(), 1)
	if _, err := a.sshConnectWith(ctx, c.ID, "", "", "", false, false, launchOpts{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3500 * time.Millisecond)
	if n := logins.Load(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

// A server that lets in and drops at once is not logged into without end: the
// attempts count on until the limit.
func TestReconnectGivesUpOnASessionThatDoesNotLast(t *testing.T) {
	a := sessionEndApp(t)
	if err := a.db.SetSetting("reconnect_max_attempts", "2"); err != nil {
		t.Fatal(err)
	}
	var logins atomic.Int32
	port := uint16(refusingServer(t, a, func() { logins.Add(1) }, true))
	cred := dbTestCred(t, a, "u", "p")
	yes := true
	c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred, AutoReconnect: &yes}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", false, false, launchOpts{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second) // attempts after 1 s and 2 s more
	if n := logins.Load(); n != 3 {
		t.Errorf("%d logins, want 3", n)
	}
}
