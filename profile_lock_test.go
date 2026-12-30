//go:build !android && !ios

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func after(d time.Duration) func() time.Duration { return func() time.Duration { return d } }

// A start during a quit is not handed to the app that is about to go: it waits
// for it, longer than the last push may take.
func TestStartDuringQuit(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
		t.Setenv(k, dir)
	}
	if err := os.MkdirAll(filepath.Dir(instanceLockPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if startWait(false) > 30*time.Second {
		t.Error("waits long for an app that never had a port")
	}
	stop, err := startInstanceServer(func(instanceMsg) {})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	defer func() { profileLock = nil }()
	for _, locks := range []bool{false, true} {
		if profileLock = nil; locks {
			if profileLock, err = lockProfile(profileLockPath()); err != nil {
				t.Fatal(err)
			}
			defer profileLock.Close()
		}
		if !trySendToRunning(nil) || startWait(false) > 30*time.Second {
			t.Fatal("a running app is not handed over to")
		}
		a := &App{markQuitting: func() { markInstanceQuitting(); panic("no store to close here") }}
		func() {
			defer func() { _ = recover() }()
			a.quitSteps()
		}()
		// Without file locks the port is all that keeps a second one away.
		if trySendToRunning(nil) == locks {
			t.Errorf("locks %v: handed over %v", locks, !locks)
		}
		if long := startWait(false) > quitPushWait+quitCommitWait; long != locks {
			t.Errorf("locks %v: waits %s", locks, startWait(false))
		}
	}
	// The process still has the profile after its listener is gone.
	stop()
	if startWait(false) <= quitPushWait+quitCommitWait {
		t.Error("the quitting mark went with the listener")
	}
	// A mark that could not be written leaves an empty file.
	if err := os.WriteFile(instanceLockPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if startWait(false) <= quitPushWait+quitCommitWait {
		t.Error("an empty file does not count as quitting")
	}
	// The next one has the profile: what is left of this one says nothing.
	profileLock.Close()
	if mine, err := claimProfile(profileLockPath(), func() bool { return false }, after(0), time.Millisecond); !mine || err != nil {
		t.Fatal(mine, err)
	}
	defer profileLock.Close()
	if startWait(false) > 30*time.Second {
		t.Error("the new instance passes for a quitting one")
	}
}

// Where files cannot be locked, the next instance may be up before the last one
// is done: what it wrote stays.
func TestStopLeavesTheNextInstanceAlone(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"XDG_DATA_HOME", "HOME", "APPDATA"} {
		t.Setenv(k, dir)
	}
	if err := os.MkdirAll(filepath.Dir(instanceLockPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	stopOld, err := startInstanceServer(func(instanceMsg) {})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan bool, 1)
	stopNew, err := startInstanceServer(func(instanceMsg) { got <- true })
	if err != nil {
		t.Fatal(err)
	}
	stopOld()
	if !trySendToRunning(nil) {
		t.Fatal("the new instance cannot be found any more")
	}
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Error("the new instance refused the hand-over")
	}
	stopNew()
	for _, p := range []string{instanceLockPath(), instanceTokenPath()} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is left behind", filepath.Base(p))
		}
	}
}

func TestOneInstancePerProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "profile.lock")
	never := func() bool { return false }
	t.Cleanup(func() { profileLock = nil })
	if mine, err := claimProfile(path, never, after(0), time.Millisecond); !mine || err != nil {
		t.Fatalf("the first: %v %v", mine, err)
	}
	first := profileLock
	if mine, err := claimProfile(path, never, after(10*time.Millisecond), time.Millisecond); mine || !errors.Is(err, errProfileInUse) {
		t.Errorf("a second next to it: %v %v", mine, err)
	}
	// Made read-only it still counts.
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if mine, err := claimProfile(path, never, after(0), time.Millisecond); mine || !errors.Is(err, errProfileInUse) {
		t.Errorf("next to a read-only one: %v %v", mine, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// What cannot be locked is not taken for one's own.
	if mine, err := claimProfile(t.TempDir(), never, after(0), time.Millisecond); mine || err == nil {
		t.Errorf("a directory in its place: %v %v", mine, err)
	}
	// The first one is up by the third look.
	n := 0
	up := func() bool { n++; return n == 3 }
	if mine, err := claimProfile(path, up, after(time.Minute), time.Millisecond); mine || err != nil || n != 3 {
		t.Errorf("handed over: %v %v after %d", mine, err, n)
	}
	// The first one quits meanwhile.
	gone := func() bool {
		if n++; n == 6 {
			first.Close()
		}
		return false
	}
	if mine, err := claimProfile(path, gone, after(time.Minute), time.Millisecond); !mine || err != nil {
		t.Errorf("after the first quit: %v %v", mine, err)
	}
	profileLock.Close()
}

// Two starts wait for an app that quits. The one that comes second then waits
// for the other to come up, and does not count the time before against it.
func TestSecondStartDuringQuit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.lock")
	f, err := lockProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	began := time.Now()
	quitting := func() bool { return time.Since(began) < 200*time.Millisecond }
	wait := func() time.Duration {
		if quitting() {
			return time.Minute
		}
		return 150 * time.Millisecond
	}
	up := func() bool { return time.Since(began) > 270*time.Millisecond }
	if mine, err := claimProfile(path, up, wait, time.Millisecond); mine || err != nil {
		t.Errorf("not handed over: %v %v", mine, err)
	}
	if mine, err := claimProfile(path, func() bool { return false }, after(10*time.Millisecond), time.Millisecond); mine || !errors.Is(err, errProfileInUse) {
		t.Errorf("waits for ever: %v %v", mine, err)
	}
}
