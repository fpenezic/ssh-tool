package ssh

import (
	"errors"
	"net"
	"sync"
)

// errAborted is what reads and writes on an aborted abortConn return.
var errAborted = errors.New("connection aborted")

// abortConn wraps the conn a hop runs over when it is tunneled through
// another SSH client (a direct-tcpip channel). Closing such a conn sends a
// channel close through the previous hop and the SSH transport on top then
// waits for its read loop, which ends only when the far side answers. A
// stalled bastion never does, so a cancelled connect would hang in Close.
// abort ends the wrapper's reads and writes locally at once and closes the
// channel in the background; the previous hop (maybe a shared prefix other
// sessions use) stays open.
type abortConn struct {
	net.Conn

	once  sync.Once
	done  chan struct{}
	reads chan readResult

	mu   sync.Mutex
	rest []byte
	rerr error
}

type readResult struct {
	b   []byte
	err error
}

func newAbortConn(c net.Conn) *abortConn {
	a := &abortConn{Conn: c, done: make(chan struct{}), reads: make(chan readResult)}
	go a.pump()
	return a
}

// pump reads the inner conn on its own goroutine, so Read can stop waiting
// for it when the conn is aborted.
func (a *abortConn) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := a.Conn.Read(buf)
		select {
		case a.reads <- readResult{append([]byte(nil), buf[:n]...), err}:
		case <-a.done:
			return
		}
		if err != nil {
			return
		}
	}
}

func (a *abortConn) Read(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.rest) > 0 {
		n := copy(p, a.rest)
		a.rest = a.rest[n:]
		return n, nil
	}
	if a.rerr != nil {
		return 0, a.rerr
	}
	select {
	case r := <-a.reads:
		n := copy(p, r.b)
		a.rest = r.b[n:]
		if r.err != nil {
			// Kept: the pump has stopped, so later reads get it from here
			// (after the rest, when there is one).
			a.rerr = r.err
			if n == 0 {
				return 0, r.err
			}
		}
		return n, nil
	case <-a.done:
		return 0, errAborted
	}
}

func (a *abortConn) Write(p []byte) (int, error) {
	select {
	case <-a.done:
		return 0, errAborted
	default:
	}
	type res struct {
		n   int
		err error
	}
	ch := make(chan res, 1)
	// A copy: after an abort Write returns while the inner write may still
	// be running, and the caller owns p again.
	buf := append([]byte(nil), p...)
	go func() {
		n, err := a.Conn.Write(buf)
		ch <- res{n, err}
	}()
	select {
	case r := <-ch:
		return r.n, r.err
	case <-a.done:
		return 0, errAborted
	}
}

// abort ends reads and writes now; the inner conn closes in the background.
func (a *abortConn) abort() {
	a.once.Do(func() {
		close(a.done)
		go func() { _ = a.Conn.Close() }()
	})
}

// Close is abort: whoever closes the hop must not wait on the far side.
func (a *abortConn) Close() error {
	a.abort()
	return nil
}
