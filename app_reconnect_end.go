package main

import (
	"context"
	"time"

	sshlayer "ssh-tool/internal/ssh"
)

// How long a closed tab and a session's successor are remembered: longer than
// a close hook or an event to the window takes.
const reconnectNotes = time.Minute

// endReconnect: the tab of this session is closed. No reconnect goes on for it
// or starts any more. When one has just come up and the tab did not hear of it
// yet, next is that session.
func (a *App) endReconnect(sessionID string) (next string) {
	a.reconnectMu.Lock() // once for all of it, or a retry gets in between
	defer a.reconnectMu.Unlock()
	if ch, ok := a.reconnects[sessionID]; ok {
		delete(a.reconnects, sessionID)
		close(ch)
	}
	if a.closedTabs == nil {
		a.closedTabs = map[string]bool{}
	}
	a.closedTabs[sessionID] = true
	time.AfterFunc(reconnectNotes, func() {
		a.reconnectMu.Lock()
		defer a.reconnectMu.Unlock()
		delete(a.closedTabs, sessionID)
	})
	next = a.successors[sessionID]
	delete(a.successors, sessionID)
	return next
}

// handOver ends the retries for oldID, newID takes its place. False when they
// were cancelled meanwhile: nobody wants the new session.
func (a *App) handOver(oldID, newID string) bool {
	a.reconnectMu.Lock()
	defer a.reconnectMu.Unlock()
	if _, wanted := a.reconnects[oldID]; !wanted {
		return false
	}
	delete(a.reconnects, oldID)
	if a.successors == nil {
		a.successors = map[string]string{}
	}
	a.successors[oldID] = newID
	time.AfterFunc(reconnectNotes, func() {
		a.reconnectMu.Lock()
		defer a.reconnectMu.Unlock()
		delete(a.successors, oldID)
	})
	return true
}

type triesKey struct{}

// withTries marks a connect as the n-th attempt of a reconnect.
func withTries(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, triesKey{}, n)
}

// triesSoFar is how many attempts a session that ended has behind it. One that
// lasted starts anew; one that ended right away counts on, or a server that lets
// in and drops at once would be logged into every second without end.
func triesSoFar(ctx context.Context, sess *sshlayer.Session) int {
	n, _ := ctx.Value(triesKey{}).(int)
	if sess.Age() > endedEarly {
		return 0
	}
	return n
}
