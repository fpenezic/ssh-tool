package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestNetBirdEntries(t *testing.T) {
	raw := json.RawMessage(`[
		{"id":"k/web=","name":"web","fqdn":"Web.nb.example.com","ip":"100.90.1.7","online":true,"connected":true,"ssh_host_key":"ssh-ed25519 AAAA"},
		{"name":"old","fqdn":"old.nb.example.com","ip":"100.90.1.9"},
		{"name":"","fqdn":"","ip":"100.90.1.10","online":true},
		{"name":"ghost"}
	]`)
	got, err := netbirdEntries(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("entries = %d, want 3: %+v", len(got), got)
	}
	if e := got[0]; e.ExternalID != "k/web=" || e.Hostname != "100.90.1.7" || e.Status != "running" {
		t.Fatalf("web = %+v", e)
	}
	if e := got[1]; e.Status != "stopped" {
		t.Fatalf("old = %+v", e)
	}
	if e := got[2]; e.Name != "100.90.1.10" || e.ExternalID != "100.90.1.10" {
		t.Fatalf("ip-only = %+v", e)
	}
	if _, err := netbirdEntries(json.RawMessage(`{}`)); err == nil {
		t.Fatal("an object should not parse as a peer list")
	}
}

func TestNetBirdFetch(t *testing.T) {
	old := NetBirdPeers
	defer func() { NetBirdPeers = old }()
	var gotBackground bool
	NetBirdPeers = func(_ context.Context, id string, background bool) (json.RawMessage, error) {
		gotBackground = background
		if id != "np1" {
			return nil, errors.New("wrong profile")
		}
		if background {
			return nil, ErrTunnelWaiting
		}
		return json.RawMessage(`[{"name":"web","ip":"100.90.1.7"}]`), nil
	}
	if _, err := (NetBird{}).Fetch(context.Background(), map[string]any{}); err == nil {
		t.Fatal("no profile should fail")
	}
	if _, err := (NetBird{}).Fetch(context.Background(), map[string]any{"network_profile_id": "np1", backgroundRefreshKey: true}); !errors.Is(err, ErrTunnelWaiting) || !gotBackground {
		t.Fatalf("background fetch: %v", err)
	}
	got, err := (NetBird{}).Fetch(context.Background(), map[string]any{"network_profile_id": "np1"})
	if err != nil || len(got) != 1 || got[0].Hostname != "100.90.1.7" {
		t.Fatalf("fetch = %+v, %v", got, err)
	}
}

// A refresh waiting for another one of the same folder returns when its
// context ends instead of waiting the other one out.
func TestRefreshGateCancellable(t *testing.T) {
	m := &Manager{refreshing: map[string]chan struct{}{}}
	gate := make(chan struct{}, 1)
	gate <- struct{}{} // another refresh holds the folder
	m.refreshing["f1"] = gate
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Refresh(ctx, "f1", false) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting refresh did not end with its context")
	}
}
