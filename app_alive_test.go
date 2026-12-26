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
		watchAlive(stop, nil, time.Millisecond, nil, &noLogin, func(err error) bool { return err == wrong }, func(context.Context) error {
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
	t.Cleanup(func() { close(stop); <-done })
	wrong := errors.New("wrong password")
	var noLogin atomic.Bool
	tried := make(chan struct{}, 100)
	go func() {
		defer close(done)
		watchAlive(stop, nil, time.Millisecond, nil, &noLogin, func(err error) bool { return err == wrong },
			func(context.Context) error { tried <- struct{}{}; return wrong }, func(string) {}, func(string) {})
	}()
	for _, when := range []string{"at first", "after the user asked again"} {
		select {
		case <-tried:
		case <-time.After(5 * time.Second):
			t.Fatalf("not tried %s", when)
		}
		for i := 0; !noLogin.Load(); i++ {
			if i == 1000 {
				t.Fatalf("not held %s", when)
			}
			time.Sleep(time.Millisecond)
		}
		select {
		case <-tried:
			t.Fatalf("tried again on its own %s", when)
		case <-time.After(30 * time.Millisecond):
		}
		noLogin.Store(false)
	}
}

func TestCheckNowDoesNotWaitForTheTimer(t *testing.T) {
	stop, done, check := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	t.Cleanup(func() { close(stop); <-done })
	var noLogin atomic.Bool
	said := make(chan string, 1)
	go func() {
		defer close(done)
		watchAlive(stop, check, time.Hour, nil, &noLogin, func(error) bool { return true },
			func(context.Context) error { return errors.New("wrong password") }, func(string) {}, func(m string) { said <- m })
	}()
	checkNow(check)
	checkNow(check) // a second one meanwhile does not block
	select {
	case m := <-said:
		if m != "wrong password" || !noLogin.Load() {
			t.Fatalf("%q, held %v", m, noLogin.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no check")
	}
}
