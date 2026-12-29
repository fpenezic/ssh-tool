//go:build !android && !ios

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOneInstancePerProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "profile.lock")
	never := func() bool { return false }
	t.Cleanup(func() { profileLock = nil })
	if mine, err := claimProfile(path, never, 0, time.Millisecond); !mine || err != nil {
		t.Fatalf("the first: %v %v", mine, err)
	}
	first := profileLock
	if mine, err := claimProfile(path, never, 10*time.Millisecond, time.Millisecond); mine || !errors.Is(err, errProfileInUse) {
		t.Errorf("a second next to it: %v %v", mine, err)
	}
	// Made read-only it still counts.
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if mine, err := claimProfile(path, never, 0, time.Millisecond); mine || !errors.Is(err, errProfileInUse) {
		t.Errorf("next to a read-only one: %v %v", mine, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// What cannot be locked is not taken for one's own.
	if mine, err := claimProfile(t.TempDir(), never, 0, time.Millisecond); mine || err == nil {
		t.Errorf("a directory in its place: %v %v", mine, err)
	}
	// The first one is up by the third look.
	n := 0
	up := func() bool { n++; return n == 3 }
	if mine, err := claimProfile(path, up, time.Minute, time.Millisecond); mine || err != nil || n != 3 {
		t.Errorf("handed over: %v %v after %d", mine, err, n)
	}
	// The first one quits meanwhile.
	gone := func() bool {
		if n++; n == 6 {
			first.Close()
		}
		return false
	}
	if mine, err := claimProfile(path, gone, time.Minute, time.Millisecond); !mine || err != nil {
		t.Errorf("after the first quit: %v %v", mine, err)
	}
	profileLock.Close()
}
