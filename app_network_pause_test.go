package main

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

type noTunnel struct{}

func (noTunnel) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("not a real tunnel")
}

// A profile paused or deleted while a connect was on its way does not end
// up with a running tunnel, whichever side of the start the change fell.
func TestPauseDuringTunnelStart(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db, wgman: wg.NewManager(), nbman: tunnelhelper.NewManager(func(string) {})}
	row, err := db.CreateNetworkProfile("corp", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	starts := 0
	start := func() (tunnelDialer, error) { starts++; return noTunnel{}, nil }

	if _, err := a.startAllowed(row.ID, start); err != nil || starts != 1 {
		t.Fatalf("running profile: %v, %d starts", err, starts)
	}

	pausing := func() (tunnelDialer, error) {
		if _, err := a.NetworkProfileSetPolicy(row.ID, wg.ModeAlways, true); err != nil {
			t.Fatal(err)
		}
		return start()
	}
	if _, err := a.startAllowed(row.ID, pausing); !errors.Is(err, errProfilePaused) {
		t.Errorf("paused during the start: err = %v", err)
	}
	starts = 0
	if _, err := a.startAllowed(row.ID, start); !errors.Is(err, errProfilePaused) || starts != 0 {
		t.Errorf("paused before the start: err = %v, %d starts", err, starts)
	}

	// row still says "not paused": the connect read it before the pause. It
	// dials directly, as a paused profile does.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := a.ensureTunnel(row); !errors.Is(err, errProfilePaused) {
		t.Errorf("old row: err = %v", err)
	}
	dial, err := a.wgDialerForCtx(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	if err := db.DeleteNetworkProfile(row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.startAllowed(row.ID, start); err == nil || starts != 0 {
		t.Errorf("deleted profile: err = %v, %d starts", err, starts)
	}
}
