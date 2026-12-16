package inventory

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

// A folder's other provider API calls (a Proxmox console) take the route
// its inventory fetch takes: the folder's network profile unless the
// provider config names one or says Direct.
func TestAPIDialerFollowsFolderNetwork(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	np := "np-folder"
	f, err := db.CreateFolder(store.NewFolder{Name: "pve", Settings: store.InheritableSettings{NetworkProfileID: &np}})
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(db, nil, nil)
	var asked []string
	old := TunnelDialContext
	defer func() { TunnelDialContext = old }()
	TunnelDialContext = func(id string, background bool) (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
		if background {
			t.Fatal("a console is a user action: it may start the tunnel")
		}
		asked = append(asked, id)
		return func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("test") }, nil
	}
	for _, tc := range []struct {
		cfg  map[string]any
		want string // "" = direct
	}{
		{map[string]any{}, "np-folder"},
		{map[string]any{"network_profile_id": "np-api"}, "np-api"},
		{map[string]any{"network_profile_id": networkDirectSentinel}, ""},
	} {
		asked = nil
		dial, pid, err := m.APIDialer(f.ID, tc.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" {
			if dial != nil || len(asked) != 0 {
				t.Fatalf("direct expected for %v, asked %v", tc.cfg, asked)
			}
			continue
		}
		if dial == nil || pid != tc.want || len(asked) != 1 || asked[0] != tc.want {
			t.Fatalf("cfg %v: want %s, asked %v", tc.cfg, tc.want, asked)
		}
	}
}
