package main

import (
	"encoding/json"
	"slices"
	"testing"
)

// An edit rebuilds the config from a typed struct per kind; the shared
// idle_stop_minutes override must survive it, and its absence too.
func TestCarryIdleStop(t *testing.T) {
	got := carryIdleStop(`{"kind":"netbird","idle_stop_minutes":-1}`, `{"kind":"netbird","device_name":"x"}`)
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatal(err)
	}
	if m["idle_stop_minutes"] != float64(-1) || m["device_name"] != "x" {
		t.Fatalf("carried = %s", got)
	}
	if got := carryIdleStop(`{"kind":"netbird"}`, `{"kind":"netbird"}`); got != `{"kind":"netbird"}` {
		t.Fatalf("no override must stay absent, got %s", got)
	}
	if p := parsePolicy(`{"idle_stop_minutes":0}`); p.IdleStopMinutes == nil || *p.IdleStopMinutes != 0 {
		t.Fatalf("0 (stop at once) must parse as a set override, got %+v", p.IdleStopMinutes)
	}
}

// What a Disconnect cuts: tabs by name with a count, a database once however
// many connections it holds, nothing for a dial that is over in a moment.
func TestNetworkProfileUsers(t *testing.T) {
	a := &App{sessionMeta: map[string]sessionMetaEntry{
		"s1": {name: "web1"}, "s2": {name: "web1"}, "s3": {name: "gw", tunnel: true}, "s4": {name: "other"},
	}}
	for _, s := range []string{"s1", "s2", "s3"} {
		a.wgAcquire("vpn", s)
	}
	a.wgAcquire("second", "s4")
	a.wgAcquire("vpn", "touch:vpn:1")
	a.wgAcquireFor("vpn", "conn:1", "app (Database)")
	a.wgAcquireFor("vpn", "conn:2", "app (Database)")
	want := []string{"app (Database)", "gw (tunnels)", "web1 (terminal) x2"}
	if got := a.NetworkProfileUsers("vpn"); !slices.Equal(got, want) {
		t.Fatalf("users = %q, want %q", got, want)
	}
	delete(a.wgSessProfile, "conn:2")
	a.wgDescribe("conn:3", "late")
	if _, kept := a.wgSessWhat["conn:3"]; kept {
		t.Fatal("a hold that is gone kept its name")
	}
}
