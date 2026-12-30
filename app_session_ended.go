package main

import (
	"time"

	sshlayer "ssh-tool/internal/ssh"
)

const (
	// A session that ends this soon may do so before its tab listens.
	endedEarly = 15 * time.Second
	// How long the tab can ask about it.
	endedKept = 30 * time.Second
)

// keepEnded keeps what a session that ended right away leaves for its tab: a
// server that refuses the shell says why and closes, sooner than the tab is
// there. Called from the close hooks.
func (a *App) keepEnded(sess *sshlayer.Session) {
	end := sess.EndState()
	if end == nil || sess.WasUserInitiated() || sess.Age() > endedEarly {
		return
	}
	snap := sessionScrollback(sess)
	snap.Ended = end
	a.endedMu.Lock()
	defer a.endedMu.Unlock()
	if a.ended == nil {
		a.ended = map[string]ScrollbackSnapshot{}
	}
	a.ended[sess.ID] = snap
	time.AfterFunc(endedKept, func() {
		a.endedMu.Lock()
		defer a.endedMu.Unlock()
		delete(a.ended, sess.ID)
	})
}

func (a *App) endedOutput(id string) ScrollbackSnapshot {
	a.endedMu.Lock()
	defer a.endedMu.Unlock()
	return a.ended[id]
}

// SshEndedState is how a session ended that did so before its tab was there to
// hear it; nil for one that runs, or ended long ago. Next is the session that a
// reconnect has put in its place already.
func (a *App) SshEndedState(sessionID string) *sshlayer.SessionState {
	end := a.endedOutput(sessionID).Ended
	if end == nil {
		return nil
	}
	st := *end
	a.reconnectMu.Lock()
	st.Next = a.successors[sessionID]
	a.reconnectMu.Unlock()
	return &st
}
