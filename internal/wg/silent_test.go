package wg

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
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
