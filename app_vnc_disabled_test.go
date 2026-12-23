//go:build !android && !ios

package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ssh-tool/internal/inventory"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// A Proxmox guest disabled while its console is open is not connected again
// by Reconnect, which asks the console's own factory, not the open call.
func TestProxmoxConsoleReconnectAsksDisabled(t *testing.T) {
	var sockets atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/vncproxy") {
			_, _ = w.Write([]byte(`{"data":{"ticket":"tick","port":"5900"}}`))
			return
		}
		sockets.Add(1) // the websocket dial
		http.Error(w, "no console here", http.StatusTeapot)
	}))
	defer srv.Close()

	a := newResolveTestApp(t)
	a.inventory = inventory.NewManager(a.db, nil, nil)
	a.vncBridge = sshlayer.NewVncBridge()
	a.vncSessions = map[string]*vncSessionMeta{}
	inv, err := a.db.CreateFolder(store.NewFolder{Name: "proxmox"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"base_url": srv.URL, "api_token_id": "u@pam!t", "api_token_secret": "x"}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: inv.ID, Provider: "proxmox", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	guest := &store.DynamicEntryLink{FolderID: inv.ID, ExternalID: "qemu:100"}
	vs, err := a.openProxmoxConsole(inv.ID, cfg, "node1", "qemu", 100, "web (console)", func() error { return a.linkedHostRefusal(guest) })
	if err != nil {
		t.Fatal(err)
	}
	open := a.vncSessions[vs.SessionID].open
	if _, err := open(context.Background()); err == nil || errors.Is(err, errConnectionDisabled) || sockets.Load() != 1 {
		t.Fatalf("enabled guest: err = %v, %d dials", err, sockets.Load())
	}
	if err := a.db.SetDynamicEntryDisabled(inv.ID, "qemu:100", true); err != nil {
		t.Fatal(err)
	}
	if _, err := open(context.Background()); !errors.Is(err, errConnectionDisabled) || sockets.Load() != 1 {
		t.Errorf("disabled guest: err = %v, %d dials", err, sockets.Load())
	}
	if got := a.VncLastError(vs.SessionID); got != errConnectionDisabled.Error() {
		t.Errorf("shown error = %q", got)
	}
}
