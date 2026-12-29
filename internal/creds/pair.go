package creds

import "sync"

// The store row that names a secret and the secret itself are two files, so
// whoever writes or reads both does it as one step: an edit under EditPair, a
// backup's copy or a pull under HoldPair.
var pair = newPairGuard()

type pairGuard struct {
	mu    sync.Mutex
	free  *sync.Cond
	edits int
	held  bool
}

func newPairGuard() *pairGuard {
	g := &pairGuard{}
	g.free = sync.NewCond(&g.mu)
	return g
}

// EditPair waits for a backup copy or a pull to finish and keeps the next one
// out until done is called. Edits do not wait for each other, and one may start
// inside another: a waiting HoldPair does not stop them. Nothing that asks the
// user or the network belongs inside.
func EditPair() (done func()) {
	pair.mu.Lock()
	for pair.held {
		pair.free.Wait()
	}
	pair.edits++
	pair.mu.Unlock()
	return sync.OnceFunc(func() {
		pair.mu.Lock()
		pair.edits--
		pair.mu.Unlock()
		pair.free.Broadcast()
	})
}

// HoldPair keeps edits out until done is called. Not from inside an EditPair.
func HoldPair() (done func()) {
	pair.mu.Lock()
	for pair.held || pair.edits > 0 {
		pair.free.Wait()
	}
	pair.held = true
	pair.mu.Unlock()
	return sync.OnceFunc(func() {
		pair.mu.Lock()
		pair.held = false
		pair.mu.Unlock()
		pair.free.Broadcast()
	})
}
