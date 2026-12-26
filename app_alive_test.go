package main

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// A Kafka or Database tab hears of the first answer and of every change,
// not of each check.
func TestWatchAliveTellsChanges(t *testing.T) {
	stop, done := make(chan struct{}), make(chan struct{})
	gone := errors.New("gone")
	wrong := errors.New("wrong password")
	var noLogin atomic.Bool
	answers := []error{nil, nil, gone, gone, nil}
	var said []string
	notes, n := 0, 0
	go func() {
		defer close(done)
		watchAlive(stop, time.Millisecond, nil, &noLogin, func(err error) bool { return err == wrong }, func(context.Context) error {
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

// A refused login is not tried again until the user asks for something.
func TestWatchAliveStopsAtARefusedLogin(t *testing.T) {
	stop, done := make(chan struct{}), make(chan struct{})
	wrong := errors.New("wrong password")
	var noLogin atomic.Bool
	var tries atomic.Int32
	go func() {
		defer close(done)
		watchAlive(stop, time.Millisecond, nil, &noLogin, func(err error) bool { return err == wrong },
			func(context.Context) error { tries.Add(1); return wrong }, func(string) {}, func(string) {})
	}()
	time.Sleep(50 * time.Millisecond)
	if n := tries.Load(); n != 1 {
		t.Fatalf("%d tries", n)
	}
	noLogin.Store(false)
	time.Sleep(50 * time.Millisecond)
	close(stop)
	<-done
	if n := tries.Load(); n != 2 {
		t.Fatalf("%d tries after the user asked again", n)
	}
}
