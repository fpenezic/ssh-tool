package main

import (
	"context"
	"errors"
	"testing"
	"time"

	sshlayer "ssh-tool/internal/ssh"
)

// A username prompt ends with its connect attempt: a cancelled reconnect
// must not sit on the prompt until promptTimeout.
func TestPromptUsernameEndsOnCancel(t *testing.T) {
	a := &App{ctx: context.Background(), pendingAuthPrompts: map[string]chan authPromptReply{}}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := a.promptUsername(ctx, sshlayer.PromptHop{Label: "t", Host: "h.example.com", Port: 22})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prompt still waiting after the attempt was cancelled")
	}
	a.pendingAuthPromptsMu.Lock()
	n := len(a.pendingAuthPrompts)
	a.pendingAuthPromptsMu.Unlock()
	if n != 0 {
		t.Fatalf("prompt left registered: %d", n)
	}
}

// Closing the reconnect's cancel channel ends the attempt in flight.
func TestReconnectAttemptCtxCancel(t *testing.T) {
	cancel := make(chan struct{})
	ctx, done := reconnectAttemptCtx(cancel, 0)
	defer done()
	close(cancel)
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("attempt context not cancelled")
	}
	ctx2, done2 := reconnectAttemptCtx(make(chan struct{}), 0)
	done2()
	if ctx2.Err() == nil {
		t.Fatal("done must release the context")
	}
}
