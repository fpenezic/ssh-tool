package main

import (
	"testing"

	"ssh-tool/internal/store"
)

func TestCopyServerIsTheSameForAnotherUser(t *testing.T) {
	at := func(user, become, host, vpn string) string {
		return copyServer(sessionMetaEntry{connectionID: user, endpoint: sessionEndpoint(&store.ResolvedSettings{Username: &user, BecomeUser: become, Hostname: host, Port: 22, NetworkProfileID: &vpn})}, "s")
	}
	a := at("root", "", "app.example.com", "v1")
	if a != at("u@example.com", "app", "app.example.com", "v1") {
		t.Error("another user makes another server")
	}
	if a == at("root", "", "db.example.com", "v1") || a == at("root", "", "app.example.com", "v2") {
		t.Error("another address or way is not the same server")
	}
}
