package ssh

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// stalled is a connection whose far end can be made to vanish without a word,
// as behind a VPN that died: writes go nowhere, reads wait.
type stalled struct {
	net.Conn
	gone chan struct{}
}

func (s *stalled) Write(p []byte) (int, error) {
	select {
	case <-s.gone:
		return len(p), nil
	default:
		return s.Conn.Write(p)
	}
}

func dialStallable(t *testing.T, srv *tunnelTestServer) (*ssh.Client, func()) {
	t.Helper()
	raw, err := net.Dial("tcp", srv.addr)
	if err != nil {
		t.Fatal(err)
	}
	sc := &stalled{Conn: raw, gone: make(chan struct{})}
	conn, chans, reqs, err := ssh.NewClientConn(sc, srv.addr, &ssh.ClientConfig{
		User: "ops", Auth: []ssh.AuthMethod{ssh.Password("secret")}, HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := ssh.NewClient(conn, chans, reqs)
	t.Cleanup(func() { _ = c.Close() })
	return c, func() { close(sc.gone) }
}

func jumpTestSettings(t *testing.T, srv *tunnelTestServer) *store.ResolvedSettings {
	t.Helper()
	host, port, _ := net.SplitHostPort(srv.addr)
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	user, pw, jp := "ops", "secret", uint16(p)
	return &store.ResolvedSettings{
		Hostname: host, Port: uint16(p), Username: &user, PasswordOverride: &pw, TunnelOnly: true,
		JumpHost: &store.JumpHostSpec{Hostname: "bastion.example.com", Port: &jp, Username: &user},
	}
}

func TestDialThroughSilentJump(t *testing.T) {
	srv := startTunnelTestServer(t)
	alive, _ := dialStallable(t, srv)
	dead, vanish := dialStallable(t, srv)
	vanish()

	var silent *JumpSilentError
	if _, err := dialThrough(alive, "hang:22", 1500*time.Millisecond); err == nil || errors.As(err, &silent) || !strings.Contains(err.Error(), "no answer within") {
		t.Errorf("a silent server behind a live jump host: %v", err)
	}
	start := time.Now()
	if _, err := dialThrough(dead, srv.addr, 1500*time.Millisecond); !errors.As(err, &silent) {
		t.Errorf("a silent jump host: %v", err)
	}
	if d := time.Since(start); d > 1450*time.Millisecond {
		t.Errorf("told after %s, not before the timeout", d)
	}
}

// A shared bastion that died is dropped and the connect goes the whole way
// again: it gets there when the way is back, and names the bastion when not.
func TestConnectOverDeadSharedBastion(t *testing.T) {
	srv := startTunnelTestServer(t)
	settings := jumpTestSettings(t, srv)
	hook, drop := JumpPrefixHook, JumpPrefixDropHook
	t.Cleanup(func() { JumpPrefixHook, JumpPrefixDropHook = hook, drop })

	run := func(second bool) (*Session, error, int, int) {
		dead, vanish := dialStallable(t, srv)
		vanish()
		next, vanishNext := dialStallable(t, srv)
		if !second {
			vanishNext()
		}
		cur, dropped, released := dead, 0, 0
		JumpPrefixHook = func(context.Context, *store.ResolvedSettings, JumpPrefixDeps) (*ssh.Client, func(), string, error) {
			return cur, func() { released++ }, "tunnel", nil
		}
		JumpPrefixDropHook = func(_ *store.ResolvedSettings, c *ssh.Client) {
			if c != cur {
				t.Error("dropped another client")
			}
			dropped++
			cur = next
		}
		s, err := Connect(context.Background(), nil, nil, settings, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 1500*time.Millisecond, nil)
		return s, err, dropped, released
	}

	s, err, dropped, released := run(true)
	if err != nil || dropped != 1 || released != 1 {
		t.Fatalf("way is back: %v, dropped %d, released %d", err, dropped, released)
	}
	s.Disconnect()

	_, err, dropped, released = run(false)
	var silent *JumpSilentError
	if !errors.As(err, &silent) || !strings.HasPrefix(err.Error(), "jump bastion.example.com: ") || dropped != 1 || released != 2 {
		t.Fatalf("still dead: %v, dropped %d, released %d", err, dropped, released)
	}
}

func TestJumpDialErrOutsideChain(t *testing.T) {
	err := jumpDialErr([]hop{{Label: "target a"}}, 0, &JumpSilentError{after: time.Second})
	if !strings.HasPrefix(err.Error(), "jump host: ") {
		t.Error(err)
	}
}
