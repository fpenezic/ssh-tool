package ssh

import (
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

// An auto-port forward restarted after a stop lands on the port it had,
// and moves on when that port was taken meanwhile.
func TestListenSticky(t *testing.T) {
	p := NewForwardPool()
	l1, port1, moved, err := p.listenSticky("fwd-a", "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 0 {
		t.Errorf("first bind reported a move from %d", moved)
	}
	l1.Close()
	l2, port2, moved, err := p.listenSticky("fwd-a", "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 0 {
		t.Errorf("sticky rebind reported a move from %d", moved)
	}
	if port2 != port1 {
		t.Errorf("restart got port %d, want the sticky %d", port2, port1)
	}
	// l2 still holds the port: a third bind must fall back, not fail.
	l3, port3, moved, err := p.listenSticky("fwd-a", "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("taken sticky port must fall back to a new one: %v", err)
	}
	if moved != port2 {
		t.Errorf("fallback reported moved=%d, want %d", moved, port2)
	}
	if port3 == port2 {
		t.Error("fell back to the port that is still held")
	}
	l2.Close()
	l3.Close()
	var _ net.Listener = l3
}

// A fixed port that is taken comes back as *PortInUseError: naming our own
// forward when one of ours holds it, "another program" otherwise.
func TestListenStickyPortInUse(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken := uint16(other.Addr().(*net.TCPAddr).Port)

	p := NewForwardPool()
	_, _, _, err = p.listenSticky("fwd-b", "127.0.0.1", taken)
	var pe *PortInUseError
	if !errors.As(err, &pe) {
		t.Fatalf("want *PortInUseError, got %T %v", err, err)
	}
	if pe.HolderID != "" || pe.Port != taken {
		t.Errorf("foreign holder: got %+v", pe)
	}

	// Register a fake running forward of ours on a second port.
	mine, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mine.Close()
	minePort := uint16(mine.Addr().(*net.TCPAddr).Port)
	p.register(&activeForward{id: "fwd-held", kind: ForwardLocal, session: &Session{ID: "s1"},
		localAddr: "127.0.0.1", localPort: minePort})
	_, _, _, err = p.listenSticky("fwd-c", "0.0.0.0", minePort)
	if !errors.As(err, &pe) || pe.HolderID != "fwd-held" {
		t.Fatalf("own holder: want fwd-held, got %v", err)
	}
	if got := p.CheckLocalPort("127.0.0.1", minePort); !got.InUse || got.HolderID != "fwd-held" {
		t.Errorf("CheckLocalPort own: %+v", got)
	}
	if got := p.CheckLocalPort("127.0.0.1", taken); !got.InUse || got.HolderID != "" {
		t.Errorf("CheckLocalPort foreign: %+v", got)
	}
}

// Stopping a forward ends the connections that are open through it, not only
// the listener.
func TestStopEndsOpenConnections(t *testing.T) {
	srv := startTunnelTestServer(t)
	echo := startEcho(t)
	s := connectTunnelOnly(t, srv.addr)
	defer s.Disconnect()
	host, portStr, _ := net.SplitHostPort(echo)
	port, _ := strconv.Atoi(portStr)
	p := NewForwardPool()
	st, err := p.StartLocal(s, "f", "127.0.0.1", 0, host, uint16(port))
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(st.LocalPort))))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 4)
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop("f"); err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("more"))
	if _, err := io.ReadFull(c, buf); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the open connection still works after Stop: %q %v", buf, err)
	}
}

func TestHostPort(t *testing.T) {
	for in, want := range map[string]string{"10.0.0.1": "10.0.0.1:80", "::1": "[::1]:80", "[::1]": "[::1]:80", "db": "db:80"} {
		if got := hostPort(in, 80); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
