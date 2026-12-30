package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// shellServer gives every login a shell run by serve.
func shellServer(t *testing.T, serve func(ssh.Channel)) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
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
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rq, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range rq {
							_ = r.Reply(true, nil)
							if r.Type == "shell" {
								go serve(ch)
							}
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func connectShell(t *testing.T, addr string, sink EventSink) *Session {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	user, pw := "u", "p"
	s, err := Connect(context.Background(), nil, nil, &store.ResolvedSettings{Hostname: host, Port: uint16(port), Username: &user, PasswordOverride: &pw, TerminalType: "xterm-256color"},
		sink, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(s.Disconnect)
	return s
}

// A server that closes the session as soon as it is open does so before there
// is a close hook: the hook still runs, once.
func TestCloseHookOfASessionThatEndedAlready(t *testing.T) {
	addr := shellServer(t, func(ch ssh.Channel) {
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{1}))
		_ = ch.Close()
	})
	s := connectShell(t, addr, nopSink{})
	select {
	case <-s.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the session goes on")
	}
	time.Sleep(20 * time.Millisecond)
	var calls atomic.Int32
	s.SetOnClose(func(string) { calls.Add(1) })
	s.Disconnect()
	s.SetOnClose(func(string) { calls.Add(1) })
	if n := calls.Load(); n != 1 {
		t.Errorf("the hook ran %d times", n)
	}
}

// slowSink takes its time with each chunk, as a busy window does.
type slowSink struct{ nopSink }

func (slowSink) EmitOutput(string, []byte, uint64) { time.Sleep(20 * time.Millisecond) }

// The close hook ends a recording, so all of the output is out before it.
func TestCloseHookComesAfterTheLastOutput(t *testing.T) {
	burst := append(bytes.Repeat([]byte("0123456789abcdef"), 4096), "the end"...)
	addr := shellServer(t, func(ch ssh.Channel) {
		_, _ = ch.Write(burst)
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
		_ = ch.Close()
	})
	s := connectShell(t, addr, slowSink{})
	got := make(chan string, 1)
	s.SetOnClose(func(string) { b, _ := s.Scrollback(); got <- string(b) })
	select {
	case out := <-got:
		if !strings.HasSuffix(out, "the end") {
			t.Errorf("the hook ran with %d of %d bytes out", len(out), len(burst))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no close hook")
	}
}

type overlapWriter struct {
	in      atomic.Int32
	overlap atomic.Bool
	mu      sync.Mutex
	got     []string
}

func (w *overlapWriter) Write(b []byte) (int, error) {
	if w.in.Add(1) != 1 {
		w.overlap.Store(true)
	}
	time.Sleep(200 * time.Microsecond)
	w.mu.Lock()
	w.got = append(w.got, string(b))
	w.mu.Unlock()
	w.in.Add(-1)
	return len(b), nil
}

func (w *overlapWriter) Close() error { return nil }

// The lines of a delayed initial command and the keystrokes typed meanwhile go
// through one writer.
func TestInitialCommandAndKeystrokesDoNotOverlap(t *testing.T) {
	w := &overlapWriter{}
	s := &Session{ID: "s", stdin: w, closed: make(chan struct{})}
	lines := strings.TrimSpace(strings.Repeat("line\n", 40))
	sendInitialCommand(s, lines, 1)
	done := func() int {
		w.mu.Lock()
		defer w.mu.Unlock()
		n := 0
		for _, g := range w.got {
			if strings.HasPrefix(g, "line") {
				n++
			}
		}
		return n
	}
	for end := time.Now().Add(5 * time.Second); done() < 40 && time.Now().Before(end); {
		_ = s.Write([]byte("k"))
	}
	if done() != 40 {
		t.Errorf("%d of 40 lines", done())
	}
	if w.overlap.Load() {
		t.Error("two writes at a time")
	}
}

// Two starts of one forward at a time: one listener, and both get it.
func TestConcurrentForwardStartsShareOneListener(t *testing.T) {
	srv := startTunnelTestServer(t)
	a, b := connectTunnelOnly(t, srv.addr), connectTunnelOnly(t, srv.addr)
	defer a.Disconnect()
	defer b.Disconnect()
	for i := range 20 {
		p := NewForwardPool()
		var wg sync.WaitGroup
		got := make([]*ForwardStatus, 2)
		errs := make([]error, 2)
		for j, s := range []*Session{a, b} {
			wg.Add(1)
			go func() { defer wg.Done(); got[j], errs[j] = p.StartDynamic(s, "f", "", 0) }()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		if got[0].LocalPort != got[1].LocalPort || got[0].SessionID != got[1].SessionID {
			t.Fatalf("run %d: ports %d and %d", i, got[0].LocalPort, got[1].LocalPort)
		}
		other := a.ID
		if got[0].SessionID == a.ID {
			other = b.ID
		}
		p.StopAllForSession(other)
		if len(p.List("")) != 1 {
			t.Fatal("the end of the other session stopped it")
		}
		p.StopAllForSession(got[0].SessionID)
		if c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(got[0].LocalPort)))); err == nil {
			_ = c.Close()
			t.Fatal("still listening")
		}
	}
}

// A forward whose session is gone neither starts nor stands in the way.
func TestForwardOfAnEndedSession(t *testing.T) {
	srv := startTunnelTestServer(t)
	a, b := connectTunnelOnly(t, srv.addr), connectTunnelOnly(t, srv.addr)
	defer b.Disconnect()
	p := NewForwardPool()
	if _, err := p.StartDynamic(a, "f", "", 0); err != nil {
		t.Fatal(err)
	}
	a.Disconnect()
	st, err := p.StartDynamic(b, "f", "", 0)
	if err != nil || st.SessionID != b.ID {
		t.Fatalf("%+v %v", st, err)
	}
	p.StopAllForSession(a.ID)
	if len(p.List(b.ID)) != 1 {
		t.Error("the old session's end took the new one's forward")
	}
	if _, err := p.StartDynamic(a, "g", "", 0); err == nil {
		t.Error("started in a session that has ended")
	}
	p.StopAllForSession(b.ID)
}

// A start does not wait for ever for another session's, whose server is silent.
func TestForwardStartDoesNotWaitForASilentServer(t *testing.T) {
	was := startWait
	startWait = 50 * time.Millisecond
	defer func() { startWait = was }()
	srv := startTunnelTestServer(t)
	a := connectTunnelOnly(t, srv.addr)
	defer a.Disconnect()
	p := NewForwardPool()
	_, done, err := p.begin(a, "f")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.StartDynamic(a, "f", "", 0); err == nil {
		t.Error("started twice")
	}
	done()
	if _, err := p.StartDynamic(a, "f", "", 0); err != nil {
		t.Error(err)
	}
	p.StopAllForSession(a.ID)
}

// A stop that comes while the server is asked for the listener counts.
func TestForwardStoppedWhileItStarts(t *testing.T) {
	srv := startTunnelTestServer(t)
	a := connectTunnelOnly(t, srv.addr)
	defer a.Disconnect()
	p := NewForwardPool()
	_, done, err := p.begin(a, "f")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Stop("f")
	if err := p.register(&activeForward{id: "f", session: a, listener: ln, state: StateListening, done: make(chan struct{})}); !errors.Is(err, ErrForwardStopped) {
		t.Errorf("registered: %v", err)
	}
	done()
	if _, err := ln.Accept(); err == nil {
		t.Error("still listening")
	}
	if _, err := p.StartDynamic(a, "f", "", 0); err != nil {
		t.Errorf("a new start: %v", err)
	}
	p.StopAllForSession(a.ID)
}

// A stop counts for a start that waits for another one, too.
func TestForwardStoppedWhileItWaits(t *testing.T) {
	srv := startTunnelTestServer(t)
	a := connectTunnelOnly(t, srv.addr)
	defer a.Disconnect()
	p := NewForwardPool()
	_, done, err := p.begin(a, "f")
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { _, err := p.StartDynamic(a, "f", "", 0); second <- err }()
	time.Sleep(100 * time.Millisecond)
	_ = p.Stop("f")
	done()
	if err := <-second; !errors.Is(err, ErrForwardStopped) || len(p.List("")) != 0 {
		t.Errorf("%v, %d running", err, len(p.List("")))
	}
}
