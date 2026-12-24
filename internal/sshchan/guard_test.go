package sshchan

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// silentConn is a session whose far end never answers.
type silentConn struct {
	ssh.Conn
	answers bool
	asked   func() // when not nil, runs as the question arrives
	over    <-chan struct{}
}

func (c silentConn) SendRequest(string, bool, []byte) (bool, []byte, error) {
	if c.asked != nil {
		c.asked()
	}
	if c.answers {
		return true, nil, nil
	}
	<-c.over
	return false, nil, errors.New("closed")
}
func (c silentConn) Close() error { return nil }

func TestGuard(t *testing.T) {
	over := make(chan struct{})
	defer close(over)
	quick := &guardTimes{askAfter: 20 * time.Millisecond, askEvery: 20 * time.Millisecond, answerIn: 50 * time.Millisecond}
	for _, answers := range []bool{true, false} {
		l := &LazySSH{client: &ssh.Client{Conn: silentConn{answers: answers, over: over}}, testTimes: quick}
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
	// The call ends while the session is still being asked: dropped all the same.
	l := &LazySSH{client: &ssh.Client{Conn: silentConn{over: over}}, testTimes: quick}
	ctx, cancel := l.Guard(30 * time.Millisecond)
	defer cancel()
	<-ctx.Done()
	time.Sleep(150 * time.Millisecond)
	if c, _ := l.current(); c != nil {
		t.Error("a dead session is kept after the call's own timeout")
	}
	// No reply, but data keeps coming: a slow link, not a dead one.
	slow := &LazySSH{testTimes: quick}
	slow.client = &ssh.Client{Conn: silentConn{over: over, asked: func() {
		time.Sleep(time.Millisecond)
		slow.heard.Store(time.Now().UnixNano())
	}}}
	if !slow.alive(slow.client) {
		t.Error("a slow session taken for dead")
	}
	// The connect that failed is what the caller is told.
	down := errors.New("jump edge: dial: i/o timeout")
	l = &LazySSH{lastErr: down, testTimes: quick}
	if err := l.Explain(context.DeadlineExceeded); err != down {
		t.Errorf("the reason of the failed connect is hidden: %v", err)
	}
	var none *LazySSH
	ctx, cancel = none.Guard(time.Minute)
	cancel()
	if ctx.Err() == nil {
		t.Error("cancel did nothing")
	}
}

// Calls at the same time share one question: asked one after the other, the
// second would run out of time waiting for its turn.
func TestGuardsShareTheQuestion(t *testing.T) {
	over := make(chan struct{})
	defer close(over)
	var asked atomic.Int32
	l := &LazySSH{testTimes: &guardTimes{askAfter: time.Millisecond, askEvery: time.Hour, answerIn: 200 * time.Millisecond}}
	l.client = &ssh.Client{Conn: silentConn{over: over, asked: func() { asked.Add(1) }}}
	var ends sync.WaitGroup
	for range 5 {
		ends.Add(1)
		go func() {
			defer ends.Done()
			if l.alive(l.client) {
				t.Error("a silent session is alive")
			}
		}()
	}
	ends.Wait()
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}
