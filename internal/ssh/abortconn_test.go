package ssh

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// stallingProxy forwards between a and b until stall is set, then stops
// moving bytes in both directions without closing anything: a bastion that
// went quiet with its TCP connection still up.
func stallingProxy(a, b net.Conn, stall *atomic.Bool) {
	cp := func(dst, src net.Conn) {
		buf := make([]byte, 4096)
		for {
			n, err := src.Read(buf)
			for stall.Load() {
				time.Sleep(10 * time.Millisecond)
			}
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go cp(a, b)
	go cp(b, a)
}

// stubbornConn is a channel conn's Close as seen from this side: it asks
// the far end to close and returns, reads and writes keep waiting for it.
type stubbornConn struct{ net.Conn }

func (stubbornConn) Close() error { return nil }

// Closing an SSH client over a stalled tunnel must not wait on the far side,
// and the call that was waiting on it must return.
func TestAbortConnUnblocksStalledClient(t *testing.T) {
	addr := muteAfterAuthServer(t)
	up, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	local, remote := net.Pipe()
	defer local.Close()
	var stall atomic.Bool
	stallingProxy(remote, up, &stall)

	ac := newAbortConn(stubbornConn{local})
	cfg := &ssh.ClientConfig{User: "u", Auth: []ssh.AuthMethod{ssh.Password("p")}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second}
	sc, chans, reqs, err := ssh.NewClientConn(ac, addr, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(sc, chans, reqs)
	stall.Store(true)

	sessDone := make(chan struct{})
	go func() {
		_, _ = client.NewSession()
		close(sessDone)
	}()
	time.Sleep(200 * time.Millisecond)

	closed := make(chan struct{})
	go func() {
		_ = client.Close()
		close(closed)
	}()
	for name, ch := range map[string]chan struct{}{"Close": closed, "NewSession": sessDone} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s still waiting on the stalled tunnel", name)
		}
	}
	stall.Store(false)
}

func TestAbortConnPassesDataThrough(t *testing.T) {
	a, b := net.Pipe()
	ac := newAbortConn(a)
	defer ac.Close()
	go func() { _, _ = b.Write([]byte("hello")); _ = b.Close() }()
	got, err := io.ReadAll(ac)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read %q %v", got, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ac.Read(make([]byte, 8))
		done <- err
	}()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatalf("read after EOF: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read after EOF blocks")
	}
	go func() { _, _ = io.Copy(io.Discard, b) }()
}
