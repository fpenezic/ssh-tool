package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/store"
)

// NetBird peers folder: a dynamic folder (provider "netbird") fed by the
// peer list the NetBird helper of one network profile reports (the
// plugin's peers event). No management API token: the list is the
// embedded client's network map, so it holds the peers this machine may
// reach. Entries dial through that profile (dynamicConnection).

// netbirdPeersWait bounds how long a manual refresh waits for a helper
// that just started to report its first peer list.
const netbirdPeersWait = 20 * time.Second

// netbirdPeersSilentAfter is how long a running helper may go without a
// peer list before a background refresh calls it too old to send one.
const netbirdPeersSilentAfter = time.Minute

var errNetbirdNoPeerList = fmt.Errorf("the NetBird plugin sends no peer list - update it in Settings -> Network profiles")

// netbirdPeers is inventory.NetBirdPeers. A manual refresh starts the
// tunnel (the same path an SSH connect takes, so a profile busy on
// another machine still offers a take-over); a background one only reads
// a running helper and otherwise leaves the cached entries.
func (a *App) netbirdPeers(ctx context.Context, profileID string, background bool) (json.RawMessage, error) {
	row, err := a.db.GetNetworkProfile(profileID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("the folder's NetBird network profile was deleted - pick another one")
	}
	if kind := parsePolicy(row.ConfigJSON).Kind; kind != kindNetbird {
		return nil, fmt.Errorf("network profile %s is not a NetBird profile", row.Name)
	}
	p := a.nbman.Get(profileID)
	if p == nil {
		if background {
			return nil, inventory.ErrTunnelWaiting
		}
		if _, err := a.ensureTunnel(row); err != nil {
			return nil, err
		}
		if p = a.nbman.Get(profileID); p == nil {
			return nil, fmt.Errorf("the NetBird tunnel %s stopped", row.Name)
		}
	}
	if l := p.PeerList(); l != nil {
		return l, nil
	}
	if background {
		// Just started: the first list is on its way. Running for a while
		// without one: a plugin older than the peers event.
		if st := a.nbman.Status(profileID); st.StartedAt > 0 && time.Since(time.Unix(st.StartedAt, 0)) > netbirdPeersSilentAfter {
			return nil, errNetbirdNoPeerList
		}
		return nil, inventory.ErrTunnelWaiting
	}
	deadline := time.NewTimer(netbirdPeersWait)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, errNetbirdNoPeerList
		case <-tick.C:
			if l := p.PeerList(); l != nil {
				return l, nil
			}
			if a.nbman.Get(profileID) != p {
				return nil, fmt.Errorf("the NetBird tunnel %s stopped", row.Name)
			}
		}
	}
}

// refreshNetbirdFolders refreshes every NetBird peers folder bound to the
// profile, after its helper reported a new peer list.
func (a *App) refreshNetbirdFolders(profileID string) {
	if a.inventory == nil {
		return
	}
	folders, err := a.db.ListDynamicFolders()
	if err != nil {
		return
	}
	for _, f := range folders {
		if id, _ := f.Config["network_profile_id"].(string); f.Provider == "netbird" && id == profileID {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = a.inventory.Refresh(ctx, f.FolderID, false)
			cancel()
		}
	}
}

// applyNetbirdRoute sends a NetBird peers entry through the folder's
// NetBird profile, whatever Network the folder itself inherits: the
// overlay address is reachable only there.
func applyNetbirdRoute(c *store.Connection, df *store.DynamicFolder) {
	if df == nil || df.Provider != "netbird" {
		return
	}
	if id, _ := df.Config["network_profile_id"].(string); id != "" {
		c.Overrides.NetworkProfileID = &id
	}
}
