package main

import (
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

// A claim published after its tunnel stopped is not kept, and the poll loop
// lives exactly as long as something is owned.
func TestPresenceClaimFollowsTheTunnel(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db, wgman: wg.NewManager(), nbman: tunnelhelper.NewManager(nil)}

	a.presencePublish("np-1", kindWireguard) // no such tunnel runs
	if len(a.presence.owned) != 0 || a.presence.pollStop != nil {
		t.Errorf("claimed a tunnel that is down: %v", a.presence.owned)
	}

	a.presence.owned = map[string]string{"np-1": kindWireguard, "np-2": kindWireguard}
	a.ensurePresencePoll()
	a.presenceClear("np-1")
	if a.presence.pollStop == nil {
		t.Error("the poll loop stopped while np-2 is owned")
	}
	a.presenceClear("np-2")
	if a.presence.pollStop != nil {
		t.Error("the poll loop runs with nothing owned")
	}
}
