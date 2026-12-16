//go:build !android && !ios

package main

import (
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

// A console's tunnel hold follows its route, and a close settles it: the
// close releases a moved hold, and a dial after the close neither takes
// one nor counts as a live console.
func TestVncTunnelHoldMoveAndClose(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db, vncSessions: map[string]*vncSessionMeta{"vnc:a": {}}}
	held := func() string {
		a.wgSessMu.Lock()
		defer a.wgSessMu.Unlock()
		return a.wgSessProfile["vnc:a"]
	}
	if !a.moveVncTunnelHold("vnc:a", "np-1") || held() != "np-1" {
		t.Fatalf("hold not taken: %q", held())
	}
	if !a.moveVncTunnelHold("vnc:a", "np-2") || held() != "np-2" {
		t.Fatalf("hold not moved: %q", held())
	}
	a.VncClose("vnc:a")
	if held() != "" {
		t.Fatalf("close left a hold on %q", held())
	}
	if a.moveVncTunnelHold("vnc:a", "np-1") {
		t.Fatal("a closed console still dials")
	}
	if held() != "" {
		t.Fatalf("a dial after close took a hold on %q", held())
	}
	a.wgSessMu.Lock()
	for _, tm := range a.wgStopTimers {
		tm.Stop()
	}
	a.wgSessMu.Unlock()
}
