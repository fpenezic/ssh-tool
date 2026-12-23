package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
	"ssh-tool/internal/wg"
)

func TestConnCheckSteps(t *testing.T) {
	s := &store.ResolvedSettings{Hostname: "t.example.com", Port: 22, JumpHost: &store.JumpHostSpec{Hostname: "b.example.com", Name: "edge"}}
	ev := func(hop int, phase, via string) sshlayer.CheckEvent {
		return sshlayer.CheckEvent{Hop: hop, Phase: phase, Via: via}
	}
	for name, c := range map[string]struct {
		events []sshlayer.CheckEvent
		err    error
		want   string
	}{
		"all good":          {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "tunnel"), ev(0, "ok", ""), ev(1, "start", ""), ev(1, "ok", "")}, nil, "ok ok ok"},
		"vpn not needed":    {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "direct"), ev(0, "reached", ""), ev(0, "ok", ""), ev(1, "start", "")}, errors.New("target: x"), "unused ok failed"},
		"vpn does not open": {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "")}, errors.New("jump edge: dial: network profile: login"), "failed waiting waiting"},
		"vpn peer silent":   {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "tunnel")}, fmt.Errorf("jump edge: dial: %w", &wg.SilentError{Name: "office", Err: errors.New("timeout")}), "failed waiting waiting"},
		"vpn after a probe": {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "direct")}, fmt.Errorf("jump edge: dial: direct dial failed (x) and tunnel failed: %w", &vpnStartError{errors.New("login")}), "failed waiting waiting"},
		"neither way":       {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "direct")}, fmt.Errorf("jump edge: dial: %w", &viaTunnelError{errors.New("via tunnel office: refused")}), "ok failed waiting"},
		"direct fails":      {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "direct")}, errors.New("jump edge: dial: refused"), "waiting failed waiting"},
		"a code is asked":   {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "tunnel"), ev(0, "reached", "")}, fmt.Errorf("jump edge: %w", sshlayer.ErrAsksMore), "ok more waiting"},
		"bastion refuses":   {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "tunnel")}, errors.New("jump edge: dial: refused"), "ok failed waiting"},
		"no login saved":    {[]sshlayer.CheckEvent{ev(0, "start", ""), ev(0, "dialed", "tunnel"), ev(0, "reached", "")}, fmt.Errorf("jump edge: %w", sshlayer.ErrNoSavedLogin), "ok reached waiting"},
	} {
		cc := newConnCheck(s, "web", "office", func([]CheckStep) {})
		for _, e := range c.events {
			cc.event(e)
		}
		var got []string
		for _, st := range cc.finish(c.err) {
			got = append(got, st.State)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, want %s", name, got, c.want)
		}
	}
	// Without a network profile there is no step for one.
	if n := len(newConnCheck(s, "web", "", nil).steps); n != 2 {
		t.Errorf("%d steps", n)
	}
}

func TestHopPasswordSaved(t *testing.T) {
	s := &store.ResolvedSettings{JumpHost: &store.JumpHostSpec{Hostname: "b", Via: &store.JumpHostSpec{Hostname: "a", VaultAccount: "k"}}}
	if !hopPasswordSaved(s) || hopPasswordSaved(&store.ResolvedSettings{JumpHost: &store.JumpHostSpec{Hostname: "b"}}) {
		t.Error("a bastion's own password is not seen")
	}
}

func TestCheckCancelledBeforeItRegistered(t *testing.T) {
	a := &App{connectCancels: map[string]*connectCancel{}}
	a.ConnectionCheckCancel("r1")
	if _, early := a.checksCancelled.Load("r1"); !early {
		t.Error("the cancel is lost")
	}
	if _, early := a.checksCancelled.Load("r2"); early {
		t.Error("another run is cancelled with it")
	}
}
