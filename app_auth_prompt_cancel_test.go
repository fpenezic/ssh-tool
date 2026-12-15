package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A username prompt ends with its connect attempt: a cancelled reconnect
// must not sit on the prompt until promptTimeout.
func TestPromptUsernameEndsOnCancel(t *testing.T) {
	a := &App{ctx: context.Background(), pendingAuthPrompts: map[string]chan authPromptReply{}}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := a.promptUsername(ctx, "t", "h.example.com", 22)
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
