package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ssh-tool/internal/backup"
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
		}, nil))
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
	var hold func(string)
	url := davServerWith(t, nil, func(name string) {
		if hold != nil {
			hold(name)
		}
	})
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
	during := ""
	hold = func(name string) {
		if name == "snapshot.stb" && during == "" {
			during = "edited while it came down"
			addConn(t, a, "during")
		}
	}
	if res, err = a.SyncPullLive(true, true); err != nil || !res.LocalChanges || during == "" || a.syncGeneration() != 0 {
		t.Fatalf("pulled over an edit made during the download: %+v %v", res, err)
	}
	a.recordSyncPushedFingerprint()
	if res, err = a.SyncPullLive(true, true); err != nil || res.LocalChanges {
		t.Fatalf("a clean profile was not pulled: %+v %v", res, err)
	}
	if last, _, _ := a.db.GetSetting("sync_last_at"); last == "" || a.syncDirty() || a.syncKnownFor("webdav").Commit == "" {
		t.Error("the pull left no clean baseline, or no time")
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
		// Cut short after the snapshot, say: repaired without an edit.
		if !c.landed && !st.LocalDirty {
			t.Errorf("%s: nothing pushes again", c.name)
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
	a.syncKnownAfterRestore()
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
	writeSyncStamp(a.syncFingerprint())
	a.syncPullMu.Lock()
	st, err := a.SyncStatus()
	a.syncPullMu.Unlock()
	if err != nil || st.State != "remote_ahead" || !st.LocalDirty {
		t.Fatalf("%+v %v", st, err)
	}
	// Decided on before the notice: still not replaced without asking.
	if res, err := a.SyncPullLive(true, true); err != nil || !res.LocalChanges {
		t.Fatalf("%+v %v", res, err)
	}
}

// Quitting does not wait for a server that stalls. An upload is given up with
// the remote as it was; a push that is past it gets the time to end.
func TestQuitPushIsCapped(t *testing.T) {
	w, c := quitPushWait, quitCommitWait
	quitPushWait, quitCommitWait = time.Second, 20*time.Second
	defer func() { quitPushWait, quitCommitWait = w, c }()
	for stall, landed := range map[string]bool{"snapshot.stb.up": false, "meta.json": true} {
		release := make(chan struct{})
		a := profileAt(t, t.TempDir(), davServerWith(t, func(name string) bool {
			if strings.HasPrefix(name, stall) {
				select {
				case <-release:
				case <-time.After(3 * time.Second):
				}
			}
			return true
		}, nil))
		if err := a.db.SetSetting("sync_auto", "1"); err != nil {
			t.Fatal(err)
		}
		addConn(t, a, "one")
		start := time.Now()
		a.syncFlushOnQuit()
		if took := time.Since(start); landed != (took > 2500*time.Millisecond) {
			t.Errorf("%s: waited %s", stall, took)
		}
		close(release)
		a.syncPullMu.Lock() // the push that was left behind has ended
		a.syncPullMu.Unlock()
		st, err := a.SyncStatus()
		if want := map[bool]string{true: "in_sync", false: "empty"}[landed]; err != nil || st.State != want || st.LocalDirty == landed {
			t.Errorf("%s: %+v %v", stall, st, err)
		}
	}
}

// A staged pull is noted at once, and the profile it replaces is not pushed
// over what was pulled.
func TestNoPushBeforeTheRestart(t *testing.T) {
	url := davServer(t)
	other := profileAt(t, t.TempDir(), url)
	addConn(t, other, "theirs")
	if _, err := other.SyncPush(false); err != nil {
		t.Fatal(err)
	}
	a := profileAt(t, t.TempDir(), url)
	_ = a.setSyncGeneration(1)
	if _, err := a.SyncPull(); err != nil {
		t.Fatal(err)
	}
	// Looking at the remote leaves the note about the profile that goes alone.
	k := a.syncKnownAll()["webdav"]
	k.Attempt = &syncAttempt{Base: 1, Generation: 2, Commit: "cut off"}
	if err := a.setSyncKnown("webdav", k); err != nil {
		t.Fatal(err)
	}
	writeSyncStamp("as it was")
	if _, err := a.SyncStatus(); err != nil || a.syncPushedFingerprint() != "as it was" {
		t.Errorf("the restored profile is marked for a push: %v", err)
	}
	if _, err := a.SyncPush(false); err == nil || !strings.Contains(err.Error(), "estart") {
		t.Errorf("pushed the old profile: %v", err)
	}
	// One that failed half-way does not wait for a restart, which would not clear
	// it: the way out is another one.
	dir := filepath.Join(filepath.Dir(store.DefaultPath()), backup.PendingDir)
	if err := os.Rename(filepath.Join(dir, "READY"), filepath.Join(dir, "STAGING")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SyncPush(false); err == nil || !strings.Contains(err.Error(), "force-push") {
		t.Errorf("after a stage that failed: %v", err)
	}
	if _, err := a.SyncPush(true); err != nil {
		t.Errorf("a failed stage blocks the forced push: %v", err)
	}
	addConn(t, a, "later")
	if _, err := a.SyncPush(false); err != nil || a.syncPendingRestore() {
		t.Errorf("after the forced push: %v", err)
	}
}
