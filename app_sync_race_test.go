package main

import (
	"testing"

	"ssh-tool/internal/store"
	"ssh-tool/internal/syncer"
)

func addConn(t *testing.T, a *App, name string) {
	t.Helper()
	if _, err := a.db.CreateConnection(store.NewConnection{Name: name, Hostname: name + ".example.com"}); err != nil {
		t.Fatal(err)
	}
}

// An edit made while a push uploads is not in it, and stays to be pushed.
func TestEditDuringPushStaysUnpushed(t *testing.T) {
	for _, quit := range []bool{false, true} {
		var a *App
		once := false
		a = profileAt(t, t.TempDir(), davServerWith(t, func(name string) bool {
			if !once {
				once = true
				addConn(t, a, "meanwhile")
			}
			return true
		}))
		addConn(t, a, "before")
		if quit {
			if err := a.db.SetSetting("sync_auto", "1"); err != nil {
				t.Fatal(err)
			}
			a.syncFlushOnQuit()
		} else if _, err := a.SyncPush(false); err != nil {
			t.Fatal(err)
		}
		if a.syncGeneration() != 1 || !once {
			t.Fatalf("quit %v: nothing was pushed", quit)
		}
		if !a.syncDirty() {
			t.Errorf("quit %v: the edit counts as pushed", quit)
		}
		if _, err := a.SyncPush(false); err != nil {
			t.Fatal(err)
		}
		if a.syncDirty() {
			t.Errorf("quit %v: still dirty after a push nobody edited in", quit)
		}
	}
}

// A pull offered as lossless is not applied over an edit made since.
func TestPullOnlyIfClean(t *testing.T) {
	url := davServer(t)
	other := profileAt(t, t.TempDir(), url)
	addConn(t, other, "theirs")
	if _, err := other.SyncPush(false); err != nil {
		t.Fatal(err)
	}
	a := profileAt(t, t.TempDir(), url)
	a.recordSyncPushedFingerprint()
	addConn(t, a, "mine")
	res, err := a.SyncPullLive(true, true)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := a.db.ListConnections(nil); !res.LocalChanges || len(list) != 1 || list[0].Name != "mine" || a.syncGeneration() != 0 {
		t.Fatalf("pulled over an edit: %+v %+v", res, list)
	}
	a.recordSyncPushedFingerprint()
	if res, err = a.SyncPullLive(true, true); err != nil || res.LocalChanges {
		t.Fatalf("a clean profile was not pulled: %+v %v", res, err)
	}
	if a.syncDirty() || a.syncKnownFor("webdav").Commit == "" {
		t.Error("the pull left no clean baseline")
	}
}

// A push whose answer got lost, or that the app did not live to see the end of,
// is known again as this machine's own.
func TestUnseenPushIsOwn(t *testing.T) {
	for _, c := range []struct {
		name    string
		landed  bool
		gen     int64 // what the settings hold then
		wantGen int64
	}{
		{"landed, rolled back here", true, 1, 2},
		{"landed, the app was closed", true, 2, 2},
		{"cut short, the app was closed", false, 2, 1},
		{"a restored backup since", true, 0, 0},
	} {
		a := profileAt(t, t.TempDir(), davServer(t))
		addConn(t, a, "one")
		if _, err := a.SyncPush(false); err != nil {
			t.Fatal(err)
		}
		if c.landed {
			if _, err := a.SyncPush(false); err != nil {
				t.Fatal(err)
			}
		}
		// As it stands before the end of the second push is noted.
		r := a.syncKnownAll()["webdav"]
		at := &syncAttempt{Base: 1, Generation: 2, Commit: "gone"}
		if c.landed {
			at.Commit = r.Commit
		}
		if err := a.setSyncKnown("webdav", syncKnown{Generation: 1, Commit: "first", Attempt: at}); err != nil {
			t.Fatal(err)
		}
		_ = a.setSyncGeneration(c.gen)
		st, err := a.SyncStatus()
		if err != nil {
			t.Fatal(err)
		}
		if a.syncGeneration() != c.wantGen || a.syncKnownAll()["webdav"].Attempt != nil {
			t.Errorf("%s: generation %d, want %d", c.name, a.syncGeneration(), c.wantGen)
		}
		if c.landed && c.wantGen == 2 && st.State != "in_sync" {
			t.Errorf("%s: %s", c.name, st.State)
		}
	}
}

// Two machines pushed the same generation: the one whose push is gone keeps its
// edits, and is told.
func TestOverwrittenPushIsTold(t *testing.T) {
	url := davServer(t)
	a := profileAt(t, t.TempDir(), url)
	addConn(t, a, "mine")
	if _, err := a.SyncPush(false); err != nil {
		t.Fatal(err)
	}
	if st, err := a.SyncStatus(); err != nil || st.State != "in_sync" || st.LocalDirty {
		t.Fatalf("%+v %v", st, err)
	}
	k := a.syncKnownAll()["webdav"]
	k.Commit = "what this machine pushed"
	if err := a.setSyncKnown("webdav", k); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SyncPush(false); !syncer.IsGenerationConflict(err) {
		t.Fatalf("pushed over the other machine's: %v", err)
	}
	st, err := a.SyncStatus()
	if err != nil || st.State != "remote_ahead" || !st.LocalDirty {
		t.Fatalf("%+v %v", st, err)
	}
	if res, err := a.SyncPullLive(true, true); err != nil || !res.LocalChanges {
		t.Fatalf("replaced without asking: %+v %v", res, err)
	}
	if _, err := a.SyncPullLive(false, false); err != nil {
		t.Fatal(err)
	}
	if st, err := a.SyncStatus(); err != nil || st.State != "in_sync" || st.LocalDirty {
		t.Fatalf("after the pull: %+v %v", st, err)
	}
}

// A backup restored at the generation of a push whose end was not seen is not
// that push.
func TestRestoredBackupForgetsPushes(t *testing.T) {
	a := profileAt(t, t.TempDir(), davServer(t))
	addConn(t, a, "one")
	if _, err := a.SyncPush(false); err != nil {
		t.Fatal(err)
	}
	landed := a.syncKnownAll()["webdav"].Commit
	if err := a.setSyncKnown("webdav", syncKnown{Attempt: &syncAttempt{Base: 0, Generation: 1, Commit: landed}}); err != nil {
		t.Fatal(err)
	}
	_ = a.setSyncGeneration(0)
	a.forgetSyncKnown()
	if st, err := a.SyncStatus(); err != nil || st.State != "remote_ahead" {
		t.Fatalf("%+v %v", st, err)
	}
}

// While a push or a pull runs, a remote that holds another push is still told.
func TestOverwrittenIsToldWhileBusy(t *testing.T) {
	a := profileAt(t, t.TempDir(), davServer(t))
	if _, err := a.SyncPush(false); err != nil {
		t.Fatal(err)
	}
	if err := a.setSyncKnown("webdav", syncKnown{Generation: 1, Commit: "mine", Pushed: true}); err != nil {
		t.Fatal(err)
	}
	a.syncPullMu.Lock()
	defer a.syncPullMu.Unlock()
	if st, err := a.SyncStatus(); err != nil || st.State != "remote_ahead" {
		t.Fatalf("%+v %v", st, err)
	}
}
