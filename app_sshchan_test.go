package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/sshchan"
	"ssh-tool/internal/store"
)

func TestTransportGate(t *testing.T) {
	a := &App{}
	jump := &store.ResolvedSettings{JumpHost: &store.JumpHostSpec{Hostname: "edge"}}
	var dialled []string
	dial := func(_ context.Context, _, addr string) (net.Conn, error) {
		dialled = append(dialled, addr)
		if addr != "b:1" {
			return nil, errors.New("down")
		}
		c, _ := net.Pipe()
		return c, nil
	}
	g := a.newTransportGate(jump, nil, dial, "a:1", "b:1")
	for range 2 {
		if err := g.wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(dialled) != 2 {
		t.Errorf("tried %v, want both once", dialled)
	}
	if err := a.newTransportGate(jump, nil, dial, "a:1").wait(context.Background()); err == nil {
		t.Error("a way that is down passed")
	}
	// Nothing can ask on a plain direct dial, so nothing is tried ahead.
	dialled = nil
	if err := a.newTransportGate(&store.ResolvedSettings{}, nil, dial, "a:1").wait(context.Background()); err != nil || dialled != nil {
		t.Errorf("direct: %v %v", err, dialled)
	}

	// The SSH transport: held while its connect waits for the user.
	answer := make(chan struct{})
	lazy := &sshchan.LazySSH{Connect: func(context.Context) (*gossh.Client, func(), error) {
		<-answer
		return &gossh.Client{}, func() {}, nil
	}}
	g = a.newTransportGate(jump, lazy, nil)
	done := make(chan error, 1)
	go func() { done <- g.wait(context.Background()) }()
	for end := time.Now().Add(3 * time.Second); !g.waiting(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not waiting")
		}
	}
	close(answer)
	if err := <-done; err != nil || g.waiting() {
		t.Errorf("after the answer: %v", err)
	}
}
