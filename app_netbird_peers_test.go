package main

import (
	"testing"

	"ssh-tool/internal/store"
)

func TestApplyNetbirdRoute(t *testing.T) {
	c := store.Connection{}
	applyNetbirdRoute(&c, &store.DynamicFolder{Provider: "hetzner", Config: map[string]any{"network_profile_id": "np1"}})
	if c.Overrides.NetworkProfileID != nil {
		t.Fatal("a cloud folder must keep the folder's own network")
	}
	applyNetbirdRoute(&c, nil)
	applyNetbirdRoute(&c, &store.DynamicFolder{Provider: "netbird", Config: map[string]any{"network_profile_id": "np1"}})
	if c.Overrides.NetworkProfileID == nil || *c.Overrides.NetworkProfileID != "np1" {
		t.Fatalf("netbird entry route = %v", c.Overrides.NetworkProfileID)
	}
}
