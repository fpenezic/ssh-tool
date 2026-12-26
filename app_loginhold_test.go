package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

// A login that did not finish holds background starts of the profile; any other
// failure (gateway down, bad certificate) does not, a start that succeeded
// while the failed one ran keeps it from holding, and the tunnel coming up
// lifts the hold.
func TestLoginHold(t *testing.T) {
	a := &App{}
	const id = "p-hold"
	t.Cleanup(func() { tunnelStarted(id) })
	login := fmt.Errorf("profile lab: %w", &tunnelhelper.LoginError{Err: errors.New("login cancelled")})

	a.holdAfterLogin(id, "lab", fmt.Errorf("profile lab: %w", errors.New("gateway does not answer")), loginUps(id))
	if a.loginHeld(id, "lab") {
		t.Fatal("held after a failure that was not a login")
	}

	gen := loginUps(id)
	tunnelStarted(id) // a newer start (Connect) came up meanwhile
	a.holdAfterLogin(id, "lab", login, gen)
	if a.loginHeld(id, "lab") {
		t.Fatal("a stale failure held the profile over a newer start")
	}

	a.holdAfterLogin(id, "lab", login, loginUps(id))
	if !a.loginHeld(id, "lab") || !a.loginHeld(id, "lab") {
		t.Fatal("not held after an unfinished login")
	}
	tunnelStarted(id)
	if a.loginHeld(id, "lab") {
		t.Fatal("still held after the tunnel came up")
	}
}

// The background mark survives the contexts the dial path derives from it
// (cancel, timeout, values), and a plain context carries none.
func TestBackgroundStartMark(t *testing.T) {
	if isBackgroundStart(context.Background()) {
		t.Fatal("a plain context is not a background start")
	}
	ctx, cancel := context.WithTimeout(withBackgroundStart(context.Background()), time.Minute)
	defer cancel()
	ctx, cancel2 := context.WithCancel(context.WithValue(ctx, struct{}{}, 1))
	defer cancel2()
	if !isBackgroundStart(ctx) {
		t.Fatal("the mark was lost in a derived context")
	}
}

// A tunnel retry that meets a held login keeps retrying (each try fails at
// once, no prompt), wrapped the way the SSH layer wraps a first-hop error.
func TestTunnelRetryableLoginHeld(t *testing.T) {
	err := fmt.Errorf("target h: dial: %w", fmt.Errorf("network profile: %w", errLoginHeld))
	if !tunnelRetryable(err) {
		t.Fatal("a held login must stay retryable")
	}
}

// Disconnect means it: what comes back on its own does not start the VPN
// again, what the user opens does.
func TestDisconnectedVPNStaysDown(t *testing.T) {
	a := newDbTestApp(t)
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	row, err := a.db.CreateNetworkProfile("office", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tunnelStarted(row.ID) })
	a.NetworkProfileStop(row.ID)
	for name, ctx := range map[string]context.Context{"a tab's reconnect": withBackgroundStart(context.Background()), "a session after a drop": withAfterDrop(context.Background())} {
		if _, err := a.ensureTunnelCtx(ctx, row); !errors.Is(err, errStoppedByUser) || !errors.Is(err, errLoginHeld) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := a.ensureTunnelCtx(context.Background(), row); errors.Is(err, errStoppedByUser) {
		t.Error("a connection the user opens is refused")
	}
	tunnelStarted(row.ID)
	if stoppedByUser(row.ID) {
		t.Error("still held after it came up")
	}
	// Disconnect while a start is under way, or while a dial takes the tunnel
	// that runs, is not undone when that one is through.
	_, err = a.startAllowed(row.ID, func() (tunnelDialer, error) {
		a.NetworkProfileStop(row.ID)
		return nil, nil
	})
	if !errors.Is(err, errStoppedByUser) || !stoppedByUser(row.ID) {
		t.Errorf("a start under way: %v, held %v", err, stoppedByUser(row.ID))
	}
	// Disconnect has set the hold, the tunnel still runs: a start that comes on
	// its own takes neither.
	if tunnelStartedSince(row.ID, nobodyAsked) || !stoppedByUser(row.ID) {
		t.Error("a start of its own lifted the hold")
	}
	liftStopped(row.ID, time.Now().Add(-time.Minute))
	if !stoppedByUser(row.ID) {
		t.Error("a browser asked for before Disconnect lifted the hold")
	}
	liftStopped(row.ID, time.Now())
	if stoppedByUser(row.ID) {
		t.Error("not lifted for a browser the user opens")
	}
}

// The open port of a VPN's browser goes with the VPN and is listed meanwhile.
func TestBrowserProxyClosesWithTheVPN(t *testing.T) {
	a := newDbTestApp(t)
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	row, err := a.db.CreateNetworkProfile("office", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tunnelStarted(row.ID) })
	port, err := a.ensureBrowserProxy(row)
	if err != nil {
		t.Fatal(err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if l := a.BrowserProxiesList(); len(l) != 1 || l[0].Port != port || l[0].Name != "office" {
		t.Errorf("listed: %+v", l)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 200 && a.BrowserProxiesList()[0].Active == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	a.NetworkProfileStop(row.ID)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("an open connection goes on: %v", err)
	}
	// The browser still sends its pages there: nobody else gets the port, and
	// nothing is answered.
	if ln, err := net.Listen("tcp", addr); err == nil {
		ln.Close()
		t.Error("the port is free under an open browser")
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		_, _ = c.Write([]byte{5, 1, 0})
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := c.Read(make([]byte, 2)); n > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("answered %d bytes, %v", n, err)
		}
		c.Close()
	}
	if l := a.BrowserProxiesList(); len(l) != 0 {
		t.Errorf("still listed: %+v", l)
	}
	if again, err := a.ensureBrowserProxy(row); err != nil || again != port {
		t.Errorf("port %d, then %d (%v)", port, again, err)
	}
	// The port is taken meanwhile: not another one while a window still uses it.
	stopBrowserProxies()
	taken, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ensureBrowserProxy(row); err == nil {
		t.Error("another port under an open window")
	}
	browserEnded(row.ID, 0)
	browserEnded(row.ID, time.Second) // handed its page over
	if _, err := a.ensureBrowserProxy(row); err == nil {
		t.Error("another port under a window that may be there")
	}
	taken.Close()
	if again, err := a.ensureBrowserProxy(row); err != nil || again != port {
		t.Errorf("port %d, then %d (%v)", port, again, err)
	}
	// A browser that was started on the port before closes nothing of this one.
	if closeBrowserProxyIf(row.ID, &browserProxy{}) || len(a.BrowserProxiesList()) != 1 {
		t.Error("closed by another browser")
	}
	// A connection that came in after the port was found idle keeps it open.
	if browserProxies.m[row.ID].idle() || closeBrowserProxyIf(row.ID, browserProxies.m[row.ID]) {
		t.Error("closed while in use")
	}
	if stoppedSince(row.ID, time.Now()) || !stoppedSince(row.ID, time.Now().Add(-time.Hour)) {
		t.Error("before or after Disconnect")
	}
	// Of the browsers the last one to end closes the port, a start that failed
	// too, but not while a page handed over may be in a window.
	open := func(want int, what string) {
		t.Helper()
		if n := len(a.BrowserProxiesList()); n != want {
			t.Errorf("%s: %d open", what, n)
		}
	}
	browserEnded(row.ID, 0)
	open(1, "a window may be there")
	_, _ = a.ensureBrowserProxy(row)
	_, _ = a.ensureBrowserProxy(row)
	browserEnded(row.ID, time.Hour)
	open(1, "one still runs")
	browserEnded(row.ID, time.Hour)
	open(0, "none runs")
	_, _ = a.ensureBrowserProxy(row)
	_, _ = a.ensureBrowserProxy(row)
	browserEnded(row.ID, 0)
	browserEnded(row.ID, 0)
	open(0, "neither started")
	for range 3 {
		_, _ = a.ensureBrowserProxy(row)
	}
	browserEnded(row.ID, time.Second) // its page went to the one that ends next
	browserEnded(row.ID, time.Hour)
	browserEnded(row.ID, 0)
	open(0, "the window's browser ended, the last start failed")
}

// What a server says before it hangs up still reaches the client; a client
// that is gone takes a silent server with it.
func TestRelaySOCKSEnds(t *testing.T) {
	pair := func() (net.Conn, net.Conn) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		a, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		b, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close(); b.Close() })
		return a, b
	}
	a := &App{}
	run := func() (client, server net.Conn, c net.Conn, done chan struct{}) {
		client, c = pair()
		up, server := pair()
		done = make(chan struct{})
		go func() { a.relaySOCKS(c, up, func(byte) {}); close(done) }()
		return client, server, c, done
	}
	wait := func(what string, done chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still relaying", what)
		}
	}

	client, server, _, done := run()
	go func() { // an upload the server does not want
		for {
			if _, err := client.Write(make([]byte, 64<<10)); err != nil {
				return
			}
		}
	}()
	_, _ = server.Read(make([]byte, 1))
	_, _ = server.Write([]byte("413 too large"))
	_ = server.Close()
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 13)
	if _, err := io.ReadFull(client, got); err != nil || string(got) != "413 too large" {
		t.Errorf("answer %q %v", got, err)
	}
	client.Close()
	wait("server hung up", done)

	_, _, c, done := run()
	c.Close()
	wait("closed with the port", done)

	// The far end is reset and the client stays open without a word.
	old := relayIdle
	relayIdle = 60 * time.Millisecond
	defer func() { relayIdle = old }()
	_, server, _, done = run()
	_ = server.(*net.TCPConn).SetLinger(0)
	server.Close()
	wait("an idle client of a server that is gone", done)
}
