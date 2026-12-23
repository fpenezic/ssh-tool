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

// A closed tab, or the caller's own cancel, ends the wait at once, also for a
// caller queued behind another one's dial.
func TestTransportGateCancel(t *testing.T) {
	a := &App{}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	g := a.newTransportGate(&store.ResolvedSettings{JumpHost: &store.JumpHostSpec{Hostname: "edge"}}, nil, dial, "a:1")
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- g.wait(context.Background()) }()
	for g.busy.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { second <- g.wait(ctx) }()
	for g.busy.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-second:
		if err == nil {
			t.Error("the cancelled caller passed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled caller still waits")
	}
	g.close()
	select {
	case err := <-first:
		if err == nil {
			t.Error("passed on a closed tab")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still waits after the close")
	}
	if g.wait(context.Background()) == nil {
		t.Error("a closed tab lets calls through")
	}
}
