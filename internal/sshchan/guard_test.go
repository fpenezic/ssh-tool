package sshchan

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// silentConn is a session whose far end never answers.
type silentConn struct {
	ssh.Conn
	answers bool
}

func (c silentConn) SendRequest(string, bool, []byte) (bool, []byte, error) {
	if c.answers {
		return true, nil, nil
	}
	select {}
}
func (c silentConn) Close() error { return nil }

func TestGuard(t *testing.T) {
	quick := &guardTimes{askAfter: 20 * time.Millisecond, askEvery: 20 * time.Millisecond, answerIn: 50 * time.Millisecond}
	for _, answers := range []bool{true, false} {
		l := &LazySSH{client: &ssh.Client{Conn: silentConn{answers: answers}}, testTimes: quick}
		ctx, cancel := l.Guard(400 * time.Millisecond)
		start := time.Now()
		<-ctx.Done()
		want := ErrSessionGone
		if answers {
			want = context.DeadlineExceeded
		}
		if cause := context.Cause(ctx); !errors.Is(cause, want) {
			t.Errorf("answers %v: %v after %s", answers, cause, time.Since(start))
		}
		cancel()
		if c, _ := l.current(); (c != nil) != answers {
			// Invalidate runs right after the call ended.
			time.Sleep(50 * time.Millisecond)
			if c, _ := l.current(); (c != nil) != answers {
				t.Errorf("answers %v: session kept %v", answers, c != nil)
			}
		}
	}
	var none *LazySSH
	ctx, cancel := none.Guard(time.Minute)
	cancel()
	if ctx.Err() == nil {
		t.Error("cancel did nothing")
	}
}
