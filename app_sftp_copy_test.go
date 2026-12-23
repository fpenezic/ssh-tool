package main

import (
	"testing"

	"ssh-tool/internal/store"
)

func TestCopyServer(t *testing.T) {
	at := func(user, become, host, vpn string) string {
		return copyServer(sessionMetaEntry{endpoint: sessionEndpoint(&store.ResolvedSettings{Username: &user, BecomeUser: become, Hostname: host, Port: 22, NetworkProfileID: &vpn})}, "s")
	}
	a := at("root", "", "app.example.com", "v1")
	if a != at("root", "app", "app.example.com", "v1") {
		t.Error("Become user makes another server")
	}
	if a == at("u@example.com", "", "app.example.com", "v1") {
		t.Error("another login can see another tree")
	}
	if a == at("root", "", "db.example.com", "v1") || a == at("root", "", "app.example.com", "v2") {
		t.Error("another address or way is not the same server")
	}
}
