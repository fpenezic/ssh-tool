//go:build !android && !ios

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"ssh-tool/internal/store"
)

// errProfileInUse: another process holds the profile.
var errProfileInUse = errors.New("another ssh-tool is running with this profile")

// errNoLocks: the profile is where files cannot be locked at all.
var errNoLocks = errors.New("no file locks here")

// profileLock stays open for the life of the process; the OS lets go of the
// lock when the process ends, however it ends.
var profileLock *os.File

func profileLockPath() string { return filepath.Join(store.DataDir(), "profile.lock") }

// lockProfile takes the profile at path for this process. errProfileInUse when
// another one has it, errNoLocks when the file system has no locks.
func lockProfile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if errors.Is(err, os.ErrPermission) {
		f, err = os.Open(path) // made read-only; that will do for a lock
	}
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// claimProfile makes this process the only one on its profile, or hands its
// arguments to the one that is and returns false. Each instance writes back the
// whole vault as it knows it, so a second one would undo the first one's saves.
//
// The hand-over alone does not settle it: an instance that is still starting
// has no port to be found at yet, and one that is quitting no longer has one.
// So while the lock is taken, both are tried until either works.
// wait is asked again each time: how long is right depends on what the other one
// does (startWait).
func claimProfile(path string, handOver func() bool, wait func() time.Duration, every time.Duration) (mine bool, err error) {
	start, last := time.Now(), time.Duration(0)
	for {
		if handOver() {
			return false, nil
		}
		f, err := lockProfile(path)
		if err == nil {
			profileLock = f
			// What the last one left, its quitting mark above all: it says
			// nothing about this one.
			_ = os.Remove(filepath.Join(filepath.Dir(path), instanceLockName))
			return true, nil
		}
		if errors.Is(err, errNoLocks) {
			log.Printf("profile lock: %v (continuing without)", err)
			return true, nil
		}
		// Any other error may pass too: a virus scanner has the file open.
		w := wait()
		if w < last { // the one that was quitting is gone, another start came first
			start = time.Now()
		}
		if last = w; time.Since(start) > w {
			if !errors.Is(err, errProfileInUse) {
				err = fmt.Errorf("the profile cannot be locked: %w", err)
			}
			return false, err
		}
		time.Sleep(every)
	}
}

// startWait is how long a start waits for the one that has the profile. One that
// quits says so (markInstanceQuitting) and may then push for up to quitPushWait +
// quitCommitWait; any other one that does not answer hangs.
func startWait(relaunched bool) time.Duration {
	if relaunched || instanceQuitting() {
		return quitPushWait + quitCommitWait + 30*time.Second // its sessions and tunnels close too
	}
	return 20 * time.Second
}

// refuseStart ends this process: the profile is not its own.
func refuseStart(err error) {
	msg := err.Error()
	if errors.Is(err, errProfileInUse) {
		msg += ", and it does not answer. Close it (or end its process) and start the app again."
	}
	msg += "\n\nProfile: " + store.DataDir()
	fmt.Fprintln(os.Stderr, appName+": "+msg)
	showStartError(msg)
	os.Exit(1)
}
