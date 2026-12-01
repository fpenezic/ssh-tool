package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestNetBirdEntries(t *testing.T) {
	raw := json.RawMessage(`[
		{"name":"web","fqdn":"Web.nb.example.com","ip":"100.90.1.7","online":true,"connected":true,"ssh":true,"ssh_host_key":"ssh-ed25519 AAAA"},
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
	if e := got[0]; e.ExternalID != "web.nb.example.com" || e.Hostname != "100.90.1.7" || e.Status != "running" || len(e.Tags) != 1 || e.Tags[0] != "netbird-ssh" {
		t.Fatalf("web = %+v", e)
	}
	if e := got[1]; e.Status != "stopped" || len(e.Tags) != 0 {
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
