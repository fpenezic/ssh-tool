package ssh

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A server that refuses says everything at once and hangs up. The version has
// to come as a message of its own, and the reason has to arrive.
func TestVncBridgePassesARefusalOn(t *testing.T) {
	const version, refusal = "RFB 003.003\n", "\x00\x00\x00\x00\x00\x00\x00\x1aToo many security failures"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte(version + refusal))
			_ = c.Close()
		}
	}()
	url, err := NewVncBridge().Mint(NewTCPUpstream(ln.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, first, err := c.Read(ctx)
	if err != nil || string(first) != version {
		t.Fatalf("first message %q %v", first, err)
	}
	_ = c.Write(ctx, websocket.MessageBinary, []byte(version)) // nobody reads it
	var rest []byte
	for len(rest) < len(refusal) {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("after %q: %v", rest, err)
		}
		rest = append(rest, b...)
	}
	if string(rest) != refusal {
		t.Errorf("%q", rest)
	}
}
