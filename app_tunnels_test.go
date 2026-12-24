package main

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"testing"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// A tunnel keeps retrying only what can heal on its own; a login or host
// key failure retried every minute would just repeat its prompt.
func TestTunnelRetryable(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	cases := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("target example.com: dial: %w", dial), true},
		{errors.New("target example.com: dial: dial tcp 192.0.2.1:22: connect: no route to host"), true},
		{errors.New("target example.com: ssh handshake: EOF"), true},
		{errors.New("target example.com: ssh: handshake failed: EOF"), true},
		{errors.New("dial tcp: lookup example.com: no such host"), true},
		{errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain"), false},
		{errors.New("ssh: handshake failed: host key rejected by user"), false},
		{fmt.Errorf("resolve: %w", store.ErrNotFound), false},
		{nil, false},
	}
	for _, c := range cases {
		if got := tunnelRetryable(c.err); got != c.want {
			t.Errorf("tunnelRetryable(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// A connected tunnel with a forward that is not listening is degraded -
// unless the user stopped that forward, which is not a fault.
func TestTunnelsListDegradedAndHandStopped(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db, pool: sshlayer.NewPool(), forwards: sshlayer.NewForwardPool(), tunnels: map[string]*tunnelEntry{}}

	on := true
	f, err := db.CreateFolder(store.NewFolder{Name: "tunnels", Settings: store.InheritableSettings{TunnelOnly: &on}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "t1", Hostname: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	addr, port, rhost := "127.0.0.1", uint16(19001), "db.example.com"
	var ids []string
	for _, auto := range []bool{true, false} {
		fw, err := db.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "local", LocalAddr: &addr, LocalPort: &port, RemoteHost: &rhost, RemotePort: &port, AutoStart: auto})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, fw.ID)
		port++
	}

	list := func() TunnelInfo {
		t.Helper()
		l, err := a.TunnelsList()
		if err != nil || len(l) != 1 {
			t.Fatalf("TunnelsList = %v, %v", l, err)
		}
		return l[0]
	}
	if got := list(); got.State != tunnelStopped || got.Degraded {
		t.Fatalf("stopped tunnel: state %q degraded %v", got.State, got.Degraded)
	}

	// Connected, nothing listening (no real session: the pool is empty).
	a.tunnels[c.ID] = &tunnelEntry{state: tunnelConnected, sessionID: "s1", stop: make(chan struct{})}
	if got := list(); !got.Degraded {
		t.Fatal("connected tunnel with no forward listening should be degraded")
	}
	a.tunnelForwardHandStopped(c.ID, ids[0])
	if got := list(); !got.Degraded {
		t.Fatal("one forward still down: should stay degraded")
	}
	a.tunnelForwardHandStopped(c.ID, ids[1])
	got := list()
	if got.Degraded {
		t.Fatal("every forward stopped by hand: not degraded")
	}
	for _, fw := range got.Forwards {
		if !fw.HandStopped {
			t.Fatalf("forward %s not marked hand-stopped", fw.ID)
		}
	}
	// Starting one again by hand clears the mark; when that start fails,
	// the forward is a fault again and says why.
	a.tunnelForwardStarted(c.ID, ids[1], "", errors.New("local port 19002 is in use"))
	got = list()
	if !got.Degraded {
		t.Fatal("a forward started again but not listening: degraded")
	}
	for _, fw := range got.Forwards {
		if fw.ID == ids[1] && (fw.HandStopped || fw.Error == "") {
			t.Fatalf("failed restart: hand_stopped %v error %q", fw.HandStopped, fw.Error)
		}
	}
}

// An ordinary connection with one forward started on its own: listed with just
// that forward, no reason for a terminal to leave its own out, and gone with
// the last one.
func TestTunnelSingleForward(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db, pool: sshlayer.NewPool(), forwards: sshlayer.NewForwardPool(), tunnels: map[string]*tunnelEntry{}}
	c, err := db.CreateConnection(store.NewConnection{Name: "app", Hostname: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	addr, port, rhost := "127.0.0.1", uint16(19011), "db.example.com"
	var ids []string
	for range 3 {
		fw, err := db.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "local", LocalAddr: &addr, LocalPort: &port, RemoteHost: &rhost, RemotePort: &port, AutoStart: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, fw.ID)
		port++
	}
	a.tunnels[c.ID] = &tunnelEntry{state: tunnelConnected, sessionID: "s1", stop: make(chan struct{}), only: map[string]bool{ids[0]: true}}
	l, err := a.TunnelsList()
	if err != nil || len(l) != 1 || !l[0].Single || len(l[0].Forwards) != 1 || l[0].Forwards[0].ID != ids[0] {
		t.Fatalf("TunnelsList = %+v, %v", l, err)
	}
	if a.tunnelHoldsForwards(c.ID) {
		t.Error("a terminal would leave its auto-start forwards out")
	}
	a.tunnelForwardStarted(c.ID, ids[2], "terminal", nil) // runs in a terminal
	a.tunnelForwardStarted(c.ID, ids[2], "s1", errors.New("port in use"))
	if e := a.tunnels[c.ID]; len(e.only) != 1 {
		t.Fatalf("counted a forward that is not on the session: %v", e.only)
	}
	a.tunnelForwardStarted(c.ID, ids[1], "s1", nil) // a second one, started there
	a.tunnelForwardHandStopped(c.ID, ids[0])
	if e := a.tunnels[c.ID]; e == nil || len(e.only) != 1 || !e.only[ids[1]] {
		t.Fatalf("entry %+v", e)
	}
	// The last one is stopped while another is coming up: that one keeps it.
	booked := a.tunnelForwardStarting(c.ID, ids[2], "s1")
	a.tunnelForwardHandStopped(c.ID, ids[1])
	if a.tunnels[c.ID] == nil {
		t.Fatal("ended under a forward that is starting")
	}
	if err := booked(nil); err != nil {
		t.Fatal(err)
	}
	if e := a.tunnels[c.ID]; e == nil || !e.only[ids[2]] {
		t.Fatalf("entry %+v", e)
	}
	// Somebody is about to start one: the last stop leaves the session.
	a.tunnelsMu.Lock()
	release := a.tunnelHold(c.ID, a.tunnels[c.ID])
	a.tunnelsMu.Unlock()
	a.tunnelForwardHandStopped(c.ID, ids[2])
	if a.tunnels[c.ID] == nil {
		t.Fatal("ended under a start that is on its way")
	}
	a.tunnelForwardStarted(c.ID, ids[2], "s1", nil)
	release()
	if a.tunnels[c.ID] == nil {
		t.Fatal("ended with a forward on it")
	}
	// Stopped before it listened: it is not taken in.
	booked = a.tunnelForwardStarting(c.ID, ids[1], "s1")
	a.tunnelForwardHandStopped(c.ID, ids[1])
	if err := booked(nil); !errors.Is(err, errStoppedWhileStarting) || a.tunnels[c.ID].only[ids[1]] {
		t.Fatalf("stopped while starting: %v, %v", err, a.tunnels[c.ID].only)
	}
	booked = a.tunnelForwardStarting(c.ID, ids[1], "s1")
	a.tunnelForwardHandStopped(c.ID, ids[2])
	if err := booked(errors.New("port in use")); err == nil {
		t.Fatal("the failure is hidden")
	}
	if len(a.tunnels) != 0 {
		t.Error("nothing left to hold, the session stays")
	}

	// Decided about one entry, meant only for that one, and only while nobody
	// joined it.
	was, now := &tunnelEntry{stop: make(chan struct{})}, &tunnelEntry{stop: make(chan struct{}), only: map[string]bool{ids[0]: true}}
	a.tunnels[c.ID] = now
	a.tunnelEnd(c.ID, was, nil)
	a.tunnelEnd(c.ID, now, tunnelHoldsNone)
	if a.tunnels[c.ID] != now {
		t.Error("a newer or joined session was ended")
	}
	a.tunnelEnd(c.ID, now, nil)
	if len(a.tunnels) != 0 {
		t.Error("not ended")
	}
}
