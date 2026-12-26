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

// A request that was refused the login shows on the tab and stops the timers
// without another try.
func TestRefusedRequestIsNotTriedAgain(t *testing.T) {
	stop, done, refusal := make(chan struct{}), make(chan struct{}), make(chan string, 1)
	t.Cleanup(func() { close(stop); <-done })
	var noLogin atomic.Bool
	said := make(chan string, 10)
	pinged := make(chan struct{}, 100)
	go func() {
		defer close(done)
		watchAlive(stop, refusal, time.Millisecond, nil, &noLogin, func(error) bool { return false },
			func(context.Context) error { pinged <- struct{}{}; return nil }, func(string) {}, func(m string) { said <- m })
	}()
	hear := func(want string) {
		t.Helper()
		select {
		case m := <-said:
			if m != want {
				t.Fatalf("%q, want %q", m, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing said, want %q", want)
		}
	}
	hear("") // the first answer
	loginRefused(&noLogin, refusal, errors.New("wrong password"))
	hear("wrong password")
	time.Sleep(5 * time.Millisecond) // a ping that was under way
	for len(pinged) > 0 {
		<-pinged
	}
	select {
	case <-pinged:
		t.Fatal("tried again")
	case m := <-said:
		t.Fatalf("said %q", m)
	case <-time.After(30 * time.Millisecond):
	}
	noLogin.Store(false) // the user asks again, and gets in
	hear("")
}
