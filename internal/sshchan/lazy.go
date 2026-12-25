// Package sshchan carries a tab's TCP connections as direct-tcpip channels
// on one SSH session to the connection's host, opened on first use and
// reopened after it drops. The Kafka and Database tabs dial through it, so
// a service that only listens on that host's loopback, or behind a bastion
// under names only the far side resolves, works without local forwards.
package sshchan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// Transport states of a LazySSH, as the tabs show them.
const (
	TransportIdle       = "idle"
	TransportConnecting = "connecting"
	TransportConnected  = "connected"
	TransportError      = "error"
	TransportClosed     = "closed"
)

// ErrTransportClosed is returned by a LazySSH after Close.
var ErrTransportClosed = errors.New("ssh transport closed")

// LazySSH holds the one SSH session a tab's connections ride on.
// It connects on first use, shares that connect between concurrent dials,
// and connects again after the session dies (Invalidate), so a dropped
// tunnel heals on the next dial instead of needing a reopened tab.
type LazySSH struct {
	// Connect opens the session and returns the client to open channels on
	// plus a func that closes the session. It runs on a context Close
	// cancels, not on a dial's context: one dial giving up must not abort a
	// handshake other dials are waiting for.
	Connect func(ctx context.Context) (*ssh.Client, func(), error)

	// Session is for the owner: what Connect opened last.
	Session atomic.Value

	mu       sync.Mutex
	client   *ssh.Client
	closeFn  func()
	inflight chan struct{} // closed when the running connect finishes
	lastErr  error
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc

	heard atomic.Int64 // when a connection over the session last got data

	asking *question // the open one, see ask

	testTimes *guardTimes
}

// Client returns the live client, connecting first if there is none.
func (l *LazySSH) Client(ctx context.Context) (*ssh.Client, error) {
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, ErrTransportClosed
		}
		if l.client != nil {
			c := l.client
			l.mu.Unlock()
			return c, nil
		}
		wait := l.inflight
		if wait == nil {
			if l.ctx == nil {
				l.ctx, l.cancel = context.WithCancel(context.Background())
			}
			wait = make(chan struct{})
			l.inflight = wait
			go l.connect(l.ctx, wait)
		}
		l.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		l.mu.Lock()
		c, err := l.client, l.lastErr
		l.mu.Unlock()
		if c != nil {
			return c, nil
		}
		if err != nil {
			return nil, err
		}
		// Invalidated between the connect and this read: go round again.
	}
}

func (l *LazySSH) connect(ctx context.Context, done chan struct{}) {
	c, closeFn, err := l.Connect(ctx)
	var discard func() // run unlocked: closing a session can block on the network
	l.mu.Lock()
	l.inflight = nil
	switch {
	case err != nil:
		l.lastErr = err
	case l.closed:
		discard = closeFn
	default:
		l.client, l.closeFn, l.lastErr = c, closeFn, nil
	}
	l.mu.Unlock()
	if discard != nil {
		discard()
	}
	close(done)
}

// Invalidate drops c if it is the current client (its session died), so the
// next dial connects again. A stale c is ignored.
func (l *LazySSH) Invalidate(c *ssh.Client) {
	l.mu.Lock()
	if c == nil || l.client != c {
		l.mu.Unlock()
		return
	}
	closeFn := l.closeFn
	l.client, l.closeFn = nil, nil
	l.mu.Unlock()
	if closeFn != nil {
		closeFn()
	}
}

// State reports the transport state and the last connect error.
func (l *LazySSH) State() (string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return TransportClosed, ""
	case l.client != nil:
		return TransportConnected, ""
	case l.inflight != nil:
		return TransportConnecting, ""
	case l.lastErr != nil:
		return TransportError, l.lastErr.Error()
	}
	return TransportIdle, ""
}

// Close tears the session down and cancels a connect in flight.
func (l *LazySSH) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	closeFn := l.closeFn
	l.client, l.closeFn = nil, nil
	cancel := l.cancel
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if closeFn != nil {
		closeFn()
	}
}

// What a slow call and the session under it get: after askAfter the session is
// asked for an answer, again every askEvery, and has answerIn to give it. That is
// long on purpose: a session taken for dead takes every query and open
// transaction of the tab with it.
type guardTimes struct{ askAfter, askEvery, answerIn time.Duration }

var defaultTimes = guardTimes{askAfter: 6 * time.Second, askEvery: 15 * time.Second, answerIn: 15 * time.Second}

func (l *LazySSH) times() guardTimes {
	if l.testTimes != nil {
		return *l.testTimes
	}
	return defaultTimes
}

// ErrSessionGone is a call that failed because the SSH session under it is not
// there any more.
var ErrSessionGone = errors.New("the SSH connection this goes through was lost, try again to connect anew")

// question is one request to the far end that still waits for its answer.
type question struct {
	c    *ssh.Client
	done chan struct{}
	err  error // valid once done is closed
}

// ask sends the question, or joins the one still open. Requests on one SSH
// connection wait for each other: with one per call, the second would be given
// its time while it is not even sent yet.
func (l *LazySSH) ask(c *ssh.Client) *question {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asking != nil && l.asking.c == c {
		return l.asking
	}
	q := &question{c: c, done: make(chan struct{})}
	l.asking = q
	go func() {
		_, _, q.err = c.SendRequest("keepalive@ssh-tool", true, nil)
		l.mu.Lock()
		if l.asking == q {
			l.asking = nil
		}
		l.mu.Unlock()
		close(q.done)
	}()
	return q
}

// alive asks the far end of c for any answer. Data that arrives meanwhile is
// one too: on a slow link a large result is queued ahead of the reply.
func (l *LazySSH) alive(c *ssh.Client) bool {
	start := time.Now().UnixNano()
	q := l.ask(c)
	select {
	case <-q.done:
		return q.err == nil
	case <-time.After(l.times().answerIn):
		return l.heard.Load() > start
	}
}

func (l *LazySSH) current() (c *ssh.Client, over bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client, l.closed
}

// Guard is the context for one call over the session. A call that waits on a
// session which does not answer is ended with ErrSessionGone as the cause,
// long before its own timeout. l may be nil (no SSH under the call).
func (l *LazySSH) Guard(timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if l == nil {
		return ctx, cancel
	}
	ctx, end := context.WithCancelCause(ctx)
	go func() {
		t := time.NewTimer(l.times().askAfter)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if c, _ := l.current(); c != nil && !l.alive(c) {
				// Dropped also when the call ended meanwhile: the next one
				// would only wait on the same dead session.
				end(ErrSessionGone)
				l.Invalidate(c)
				return
			}
			t.Reset(l.times().askEvery)
		}
	}()
	return ctx, func() { end(nil); cancel() }
}

// Explain says so when err comes from the SSH session under a call: an "EOF"
// or a timeout of a database tells nothing about the way to it. The dead
// session is dropped, so the next dial goes the whole way again and fails, if
// it does, at the step that is down. An error of that dial is passed on as is.
func (l *LazySSH) Explain(err error) error {
	if l == nil || err == nil || errors.Is(err, ErrSessionGone) || !maybeTransport(err) {
		return err
	}
	l.mu.Lock()
	c, over, connecting, failed := l.client, l.closed, l.inflight != nil, l.lastErr
	l.mu.Unlock()
	switch {
	case over || c == nil && connecting:
		return err
	case c == nil && failed != nil:
		return failed
	case c != nil && l.alive(c):
		return err // the error is the server's own
	}
	l.Invalidate(c)
	return fmt.Errorf("%w (%w)", ErrSessionGone, err)
}

func maybeTransport(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, s := range []string{"eof", "invalid connection", "bad connection", "broken pipe", "use of closed", "connection reset", "deadline exceeded", "timeout"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// Dial opens a connection as a direct-tcpip channel. The address is
// resolved by the SSH server, so names that only exist on the far side
// (advertised broker names, a database's internal host) work. A refused
// channel (nothing listening, name unknown there) is the far side's answer
// and returned as is; any other failure means
// the session is gone, so it is dropped and the dial tried once more on a
// fresh one.
func (l *LazySSH) Dial(ctx context.Context, _, addr string) (net.Conn, error) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var c *ssh.Client
		if c, err = l.Client(ctx); err != nil {
			return nil, err
		}
		var conn net.Conn
		if conn, err = c.DialContext(ctx, "tcp", addr); err == nil {
			return heardConn{conn, &l.heard}, nil
		}
		var refused *ssh.OpenChannelError
		if errors.As(err, &refused) || ctx.Err() != nil {
			return nil, err
		}
		l.Invalidate(c)
	}
	return nil, err
}

// heardConn notes when data arrives.
type heardConn struct {
	net.Conn
	at *atomic.Int64
}

func (c heardConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.at.Store(time.Now().UnixNano())
	}
	return n, err
}
