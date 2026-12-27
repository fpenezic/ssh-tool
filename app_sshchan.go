package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/sshchan"
	"ssh-tool/internal/store"
)

// tabKindLabel tells a Kafka or Database tab from the terminal of the same
// connection.
var tabKindLabel = map[string]string{"kafka": " (Kafka)", "db": " (Database)"}

// sshChanConnect builds the LazySSH connect of a tab that tunnels through
// its connection (Kafka, Database): a tunnel-only session to the
// connection's host, with the credentials a terminal connect would use.
// kind prefixes the errors and the audit action ("kafka.ssh_connect").
func (a *App) sshChanConnect(began context.Context, kind, connectionID string, conn *store.Connection, resolved *store.ResolvedSettings, lazy *sshchan.LazySSH) func(context.Context) (*gossh.Client, func(), error) {
	// The first connect is the tab the user just opened: it may log the VPN
	// in, and lifts a hold. Every later one is the tab's client connecting
	// again on its own after a drop (the Kafka client every few seconds),
	// with nobody at the screen: a VPN login it starts is held once one did
	// not finish (app_loginhold.go).
	var tried atomic.Bool
	return func(ctx context.Context) (*gossh.Client, func(), error) {
		if tried.CompareAndSwap(false, true) {
			ctx = sameAsker(ctx, began)
		} else {
			ctx = withBackgroundStart(ctx)
		}
		settings := *resolved
		settings.TunnelOnly = true
		a.useSavedLogin(conn, &settings)
		sess, err := sshlayer.Connect(ctx, a.db, a.vault, &settings, sshChanNullSink{},
			a.makeHostKeyCallback(), a.makeAlgoLookup(), a.connectTimeout(), nil)
		if err != nil {
			if !errors.Is(err, errLoginHeld) { // the hold logs once a minute
				log.Printf("%s: ssh connect %s: %v", kind, connectionID, err)
			}
			return nil, nil, fmt.Errorf("%s ssh connect: %w", kind, err)
		}
		client := sess.TargetClient()
		if client == nil {
			sess.Disconnect()
			return nil, nil, fmt.Errorf("%s ssh connect: no live ssh client", kind)
		}
		// A dropped session clears itself so the next dial connects again.
		// In a goroutine: the close hook runs inside the session's
		// close-once, and Invalidate's Disconnect enters it again.
		sess.SetOnClose(func(id string) { a.wgRelease(id); go lazy.Invalidate(client) })
		a.wgHoldFor(sess, &settings, conn.Name+tabKindLabel[kind]) // or the VPN stops as idle under the open tab
		lazy.Session.Store(sess)
		a.recordAudit(kind+".ssh_connect", connectionID, map[string]string{
			"host": settings.Hostname,
		})
		return client, sess.Disconnect, nil
	}
}

// sshChanNullSink drops the session events: a tunnelled tab has no
// terminal to render them. Its own type, not the VNC one - app_vnc.go is
// desktop-only and this file builds on android too.
type sshChanNullSink struct{}

func (sshChanNullSink) EmitState(string, sshlayer.SessionState) {}
func (sshChanNullSink) EmitOutput(string, []byte, uint64)       {}
func (sshChanNullSink) EmitExitStatus(string, uint32)           {}
func (sshChanNullSink) EmitDebug(string, string)                {}

// viaDial dials each connection the way DialVia does: from the last jump
// host through the shared bastion pool, else from here over the
// connection's network profile. The direct transport of the Kafka and
// Database tabs; what names it (wgAcquireFor).
func (a *App) viaDial(began context.Context, what string, settings *store.ResolvedSettings) func(ctx context.Context, network, addr string) (net.Conn, error) {
	// Like the SSH transport above: the first dial is the tab being opened,
	// the rest are the client redialing by itself.
	var tried atomic.Bool
	return func(ctx context.Context, _, addr string) (net.Conn, error) {
		if tried.CompareAndSwap(false, true) {
			ctx = sameAsker(ctx, began)
		} else {
			ctx = withBackgroundStart(ctx)
		}
		via := ""
		ctx = context.WithValue(ctx, sshlayer.DialedViaKey{}, &via)
		c, cleanup, err := sshlayer.DialVia(ctx, a.db, a.vault, settings, addr,
			a.makeHostKeyCallback(), a.makeAlgoLookup(), a.connectTimeout())
		if err != nil {
			return nil, err
		}
		if id := settings.NetworkProfileID; id != nil && via == "tunnel" {
			// The VPN stays up as long as the connection does.
			hold, done := "conn:"+uuid.NewString(), cleanup
			a.wgAcquireFor(*id, hold, what)
			cleanup = func() { done(); a.wgRelease(hold) }
		}
		return &cleanupConn{Conn: c, cleanup: cleanup}, nil
	}
}

// cleanupConn runs DialVia's cleanup (which releases a pooled bastion) when
// the broker connection closes.
type cleanupConn struct {
	net.Conn
	once    sync.Once
	cleanup func()
}

func (c *cleanupConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.cleanup)
	return err
}

// transportWait is how long a tab's call waits for the way to its host. Long:
// a host key or login question may be on the screen all that while.
const transportWait = 10 * time.Minute

// gateHold is how long the connection that proved the way stays open.
const gateHold = 15 * time.Second

// transportGate holds a Database or Kafka call back until the way to the
// host stands, so the call's own time (and the 20 s a driver gives one dial)
// does not run while the user answers a question.
type transportGate struct {
	lazy *sshchan.LazySSH // the SSH transport, nil for the others
	// dial and addrs try the other transports once, when a question can come
	// up on the way (jump hosts, a VPN's login). dial nil = nothing to wait for.
	dial  func(ctx context.Context, network, addr string) (net.Conn, error)
	addrs []string // any one that answers will do

	turn   chan struct{} // holds one token: one caller tries at a time
	passed bool          // with the token
	busy   atomic.Int32
	life   context.Context // over when the tab is closed
	close  context.CancelFunc
}

func (a *App) newTransportGate(settings *store.ResolvedSettings, lazy *sshchan.LazySSH, dial func(context.Context, string, string) (net.Conn, error), addrs ...string) *transportGate {
	g := &transportGate{lazy: lazy, turn: make(chan struct{}, 1)}
	g.turn <- struct{}{}
	g.life, g.close = context.WithCancel(context.Background())
	if lazy == nil && (settings.JumpHost != nil || settings.NetworkProfileID != nil) {
		g.dial, g.addrs = dial, addrs
	}
	return g
}

func (g *transportGate) wait(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if err := g.life.Err(); err != nil {
		return err
	}
	if g.lazy == nil && g.dial == nil {
		return nil
	}
	g.busy.Add(1)
	defer g.busy.Add(-1)
	ctx, cancel := context.WithTimeout(ctx, transportWait)
	defer cancel()
	defer context.AfterFunc(g.life, cancel)()
	if g.lazy != nil {
		if _, err := g.lazy.Client(ctx); err != nil {
			return err
		}
		return ctx.Err()
	}
	select {
	case <-g.turn:
		defer func() { g.turn <- struct{}{} }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if g.passed {
		return nil
	}
	var err error
	for _, addr := range g.addrs {
		var c net.Conn
		if c, err = g.dial(ctx, "tcp", addr); err == nil {
			// Kept for a moment: it holds the bastion login the user may
			// just have typed until the real connection rides on it too.
			hold := time.AfterFunc(gateHold, func() { _ = c.Close() })
			context.AfterFunc(g.life, func() {
				if hold.Stop() {
					_ = c.Close()
				}
			})
			g.passed = true
			return nil
		}
	}
	return err
}

// waiting is true while a call is held back.
func (g *transportGate) waiting() bool { return g != nil && g.busy.Load() > 0 }

// overSSH passes a call's result on, with a failure that comes from the SSH
// session under it named as that: overSSH(call(ctx))(ctx, lazy), ctx from
// lazy.Guard. What a call made of a session that went away is no answer.
func overSSH[T any](v T, err error) func(context.Context, *sshchan.LazySSH) (T, error) {
	return func(ctx context.Context, l *sshchan.LazySSH) (T, error) {
		if context.Cause(ctx) == sshchan.ErrSessionGone {
			var none T
			return none, sshchan.ErrSessionGone
		}
		return v, l.Explain(err)
	}
}
