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

// profileLock stays open for the life of the process; the OS lets go of the
// lock when the process ends, however it ends.
var profileLock *os.File

func profileLockPath() string { return filepath.Join(store.DataDir(), "profile.lock") }

// lockProfile takes the profile at path for this process. errProfileInUse when
// another one has it; any other error means it cannot be locked here at all (a
// file system without locks).
func lockProfile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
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
func claimProfile(path string, handOver func() bool, wait, every time.Duration) (mine bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		if handOver() {
			return false, nil
		}
		f, err := lockProfile(path)
		if err == nil {
			profileLock = f
			return true, nil
		}
		if !errors.Is(err, errProfileInUse) {
			log.Printf("profile lock: %v (continuing without)", err)
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, err
		}
		time.Sleep(every)
	}
}

// refuseSecondInstance ends this process: the profile stays taken and nobody
// answers there.
func refuseSecondInstance(err error) {
	msg := fmt.Sprintf("%v, and it does not answer. Close it (or end its process) and start the app again.\n\nProfile: %s", err, store.DataDir())
	fmt.Fprintln(os.Stderr, appName+": "+msg)
	showStartError(msg)
	os.Exit(1)
}
