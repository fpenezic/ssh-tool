package wg

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// A dial through a tunnel whose peer never answers blames the VPN.
func TestSilentPeer(t *testing.T) {
	sink, err := net.ListenPacket("udp", "127.0.0.1:0") // takes packets, says nothing
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	key := func(b byte) string {
		k := make([]byte, 32)
		k[0], k[31] = b&248, 64
		return base64.StdEncoding.EncodeToString(k)
	}
	m := NewManager()
	defer m.StopAll()
	tun, err := m.Ensure(&Profile{ID: "p", Name: "office", PrivateKey: key(8), Addresses: []string{"10.9.0.2/32"},
		Peers: []Peer{{PublicKey: key(16), Endpoint: sink.LocalAddr().String(), AllowedIPs: []string{"10.9.0.0/24"}}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = sink.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := sink.ReadFrom(make([]byte, 2000)); err != nil {
		t.Errorf("no handshake was tried at the start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err = tun.DialContext(ctx, "tcp", "10.9.0.1:22")
	var se *SilentError
	if !errors.As(err, &se) || se.LastHandshake != 0 || !strings.HasPrefix(err.Error(), `VPN "office" did not answer (0 B received): `) {
		t.Errorf("dial: %v", err)
	}
	if st := m.Status("p"); !st.Running || st.LastHandshake != 0 {
		t.Errorf("status %+v", st)
	}
	// No peer carries this address: the VPN is not what is wrong.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	if _, err = tun.DialContext(ctx2, "tcp", "10.8.0.1:22"); errors.As(err, &se) {
		t.Errorf("address outside every peer: %v", err)
	}
	// The user's own cancel is not the VPN's fault.
	gone, stop := context.WithCancel(context.Background())
	stop()
	if _, err = tun.DialContext(gone, "tcp", "10.9.0.1:22"); errors.As(err, &se) {
		t.Errorf("cancelled dial: %v", err)
	}
}

// Longest prefix first; of equal ones the peer configured last, as the device
// has it.
func TestPeerForRoutes(t *testing.T) {
	tun := &Tunnel{routes: []peerRoute{
		{netip.MustParsePrefix("10.0.0.0/8"), "a"}, {netip.MustParsePrefix("10.1.0.0/16"), "b"}, {netip.MustParsePrefix("10.0.0.0/8"), "c"},
	}}
	for ip, want := range map[string]string{"10.1.2.3": "b", "10.2.0.1": "c", "192.0.2.1": ""} {
		if got, ok := tun.routeFor(netip.MustParseAddr(ip)); got != want || ok != (want != "") {
			t.Errorf("%s: peer %q", ip, got)
		}
	}
}

// A peer that answered a moment ago and died is told from one that lives in
// front of a dead host.
func TestPeerDiedAfterItAnswered(t *testing.T) {
	t.Parallel()
	priv := func(b byte) device.NoisePrivateKey {
		var k device.NoisePrivateKey
		k[0], k[31] = b&248, 64
		return k
	}
	pub := func(k device.NoisePrivateKey) []byte {
		p, err := curve25519.X25519(k[:], curve25519.Basepoint)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	mine, theirs := priv(8), priv(16)
	tdev, tnet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("10.9.0.1")}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	far := device.NewDevice(tdev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer far.Close()
	if err := far.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=0\npublic_key=%x\nallowed_ip=10.9.0.2/32\n", hex.EncodeToString(theirs[:]), pub(mine))); err != nil {
		t.Fatal(err)
	}
	if err := far.Up(); err != nil {
		t.Fatal(err)
	}
	ln, err := tnet.ListenTCP(&net.TCPAddr{Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dump, _ := far.IpcGet()
	port := ""
	for _, l := range strings.Split(dump, "\n") {
		if v, ok := strings.CutPrefix(l, "listen_port="); ok {
			port = v
		}
	}
	m := NewManager()
	defer m.StopAll()
	told := make(chan string, 8)
	m.OnSilence = func(id string) { told <- id }
	tun, err := m.Ensure(&Profile{ID: "p", Name: "office", PrivateKey: base64.StdEncoding.EncodeToString(mine[:]), Addresses: []string{"10.9.0.2/32"}, DNS: []string{"10.9.0.1"},
		Peers: []Peer{{PublicKey: base64.StdEncoding.EncodeToString(pub(theirs)), Endpoint: "127.0.0.1:" + port, AllowedIPs: []string{"10.9.0.0/24"}}}})
	if err != nil {
		t.Fatal(err)
	}
	dial := func(addr string, d time.Duration) error {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		c, err := tun.DialContext(ctx, "tcp", addr)
		if c != nil {
			c.Close()
		}
		return err
	}
	if err := dial("10.9.0.1:22", 3*time.Second); err != nil {
		t.Fatalf("the peer does not work: %v", err)
	}
	// By address and by name: nobody answers the lookup, which gives up long
	// before the dial would.
	both := func(want bool, what string) {
		var wg sync.WaitGroup
		for _, addr := range []string{"10.9.0.77:22", "db.office.example.com:22"} {
			wg.Go(func() {
				var se *SilentError
				if err := dial(addr, 13*time.Second); err == nil || errors.As(err, &se) != want {
					t.Errorf("%s, %s: %v", what, addr, err)
				}
			})
		}
		wg.Wait()
	}
	time.Sleep(3 * time.Second) // a second handshake is not sent sooner
	both(false, "a dead host behind a living VPN")
	if m.Status("p").Silent || len(told) != 0 {
		t.Error("a living VPN shown as silent")
	}
	far.Close()
	both(true, "the VPN died")
	if !m.Status("p").Silent {
		t.Error("a dead VPN not shown as silent")
	}
	select {
	case id := <-told:
		if id != "p" {
			t.Errorf("told about %q", id)
		}
	case <-time.After(time.Second):
		t.Error("nobody was told")
	}
	// Heard again: what was counted when it fell silent is old news.
	tun.mu.Lock()
	tun.silent.was.RxBytes--
	tun.mu.Unlock()
	if m.Status("p").Silent {
		t.Error("still silent after the peer was heard")
	}
}
