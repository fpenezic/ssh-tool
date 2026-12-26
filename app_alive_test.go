package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// A Kafka or Database tab hears of the first answer and of every change,
// not of each check.
func TestWatchAliveTellsChanges(t *testing.T) {
	stop, done := make(chan struct{}), make(chan struct{})
	gone := errors.New("gone")
	answers := []error{nil, nil, gone, gone, nil}
	var said []string
	notes, n := 0, 0
	go func() {
		defer close(done)
		watchAlive(stop, time.Millisecond, nil, func(context.Context) error {
			if n == len(answers) {
				close(stop)
				return errors.New("closed while asking")
			}
			n++
			return answers[n-1]
		}, func(string) { notes++ }, func(m string) { said = append(said, m) })
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after stop")
	}
	if !slices.Equal(said, []string{"", "gone", ""}) || notes != len(answers) {
		t.Fatalf("said %q, %d notes", said, notes)
	}
}
