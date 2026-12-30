package main

import (
	"encoding/json"
	"log"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/store"
	"ssh-tool/internal/syncer"
)

// Which push this machine last saw on each sync remote, next to the generation
// in the settings. The generation travels in the snapshot and is only a number;
// this is the push itself (syncer.Meta.Commit), and what this machine knows
// about a push of its own that it cannot tell the end of. Machine-local.

const syncKnownKey = "sync_known_v1"

func init() { localStateKeys[syncKnownKey] = true }

type syncKnown struct {
	Generation int64  `json:"generation"`
	Commit     string `json:"commit"`
	// Pushed: it was this machine's own push, so nobody else has what it held
	// if another one stands in its place.
	Pushed bool `json:"pushed,omitempty"`
	// Attempt is a push that began and has not reported its end.
	Attempt *syncAttempt `json:"attempt,omitempty"`
}

type syncAttempt struct {
	Base       int64  `json:"base"` // the generation before it
	Generation int64  `json:"generation"`
	Commit     string `json:"commit,omitempty"` // "" while it was still uploading
}

func (a *App) syncKnownAll() map[string]syncKnown {
	out := map[string]syncKnown{}
	if v, ok := a.localSettingGet(syncKnownKey); ok {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

func (a *App) setSyncKnown(transport string, k syncKnown) error {
	all := a.syncKnownAll()
	all[transport] = k
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return a.localSettingSet(syncKnownKey, string(b))
}

// syncKnownFor is the push that goes with the present generation. Without one
// (a restored backup, a pull that waits for a restart, an older app) only the
// number is known.
func (a *App) syncKnownFor(transport string) syncer.Known {
	k := syncer.Known{Generation: a.syncGenerationFor(transport)}
	if r := a.syncKnownAll()[transport]; r.Generation == k.Generation {
		k.Commit = r.Commit
	}
	return k
}

// settleAttempt ends a push of this machine whose end it did not see (the app
// was closed, the answer got lost), now that the remote says what is there.
// Without it this machine would take its own push for another one's, or wait for
// a generation nobody has. Call with syncPullMu held.
func (a *App) settleAttempt(transport string, meta *syncer.Meta) {
	r := a.syncKnownAll()[transport]
	t := r.Attempt
	if t == nil {
		return
	}
	r.Attempt = nil
	gen := a.syncGenerationFor(transport)
	if gen != t.Base && gen != t.Generation {
		_ = a.setSyncKnown(transport, r) // a pull or a restored backup came since
		return
	}
	to := t.Base
	if meta != nil && t.Commit != "" && meta.Commit() == t.Commit {
		// It landed. The stamp stays the one before it: what was edited since
		// cannot be told, so one more push follows rather than none.
		to = t.Generation
		r.Generation, r.Commit, r.Pushed = t.Generation, t.Commit, true
	} else if t.Commit != "" && (meta == nil || meta.Generation == t.Base) {
		// It may have stopped between the snapshot and the record, which nobody
		// can pull. The next push repairs that, also with nothing edited here.
		writeSyncStamp(syncRepushPrefix + "interrupted")
	}
	if gen != to {
		if err := a.setSyncGenerationFor(transport, to); err != nil {
			return // again the next time
		}
		log.Printf("sync: an earlier push of this machine ended unseen, generation %d is the one that counts", to)
	}
	_ = a.setSyncKnown(transport, r)
}

// syncOverwritten: the remote is at this machine's generation with another
// machine's push. own: that one stands where this machine's own push was, so
// what this machine holds is nowhere else.
func (a *App) syncOverwritten(transport string, meta *syncer.Meta) (over, own bool) {
	k := a.syncKnownFor(transport)
	if k.Commit == "" || meta.Generation != k.Generation || meta.Commit() == k.Commit {
		return false, false
	}
	return true, a.syncKnownAll()[transport].Pushed
}

// lookAtRemote settles what an earlier push left open and tells whether another
// machine's push took the place of the one this machine knows. When that was this
// machine's own (own), the profile counts as edited: a pull has to ask. now is
// the record this was told from.
func (a *App) lookAtRemote(dav syncer.Transport, transport string, meta *syncer.Meta) (now *syncer.Meta, over, own bool) {
	now = meta
	if !a.syncPullMu.TryLock() {
		// A push or a pull is running, which settles and stamps itself.
		over, own = a.syncOverwritten(transport, now)
		return now, over, own
	}
	defer a.syncPullMu.Unlock()
	// Not while another profile waits for the restart: the note is about the one
	// it replaces, and goes with it (syncKnownAfterRestore).
	if a.syncKnownAll()[transport].Attempt != nil && (!backup.StageReady(store.DefaultPath()) || a.SyncVaultPending()) {
		// meta may be from before that push ended: look again, now that none runs.
		again, err := syncer.FetchMeta(dav)
		if err != nil {
			return now, false, false
		}
		now = again
		a.settleAttempt(transport, now)
	}
	over, own = a.syncOverwritten(transport, now)
	if own {
		writeSyncStamp(syncRepushPrefix + "overwritten")
	}
	return now, over, own
}

// syncKnownAfterRestore: what is noted about this machine's own pushes is not
// about the profile a restored backup puts in place, which may stand at the same
// generation with other content. Which push the remote held at that generation
// stays true.
func (a *App) syncKnownAfterRestore() {
	for transport, k := range a.syncKnownAll() {
		k.Attempt, k.Pushed = nil, false
		if err := a.setSyncKnown(transport, k); err != nil {
			log.Printf("sync: %v", err)
		}
	}
}
