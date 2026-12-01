package inventory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NetBirdPeers, when non-nil, returns the peer list the NetBird helper of
// the named network profile last reported (the peers event, a JSON
// array). Wired by the host app like TunnelDialContext. background=true
// must not start the tunnel: it returns ErrTunnelWaiting when the helper
// is not running, so the cached entries stay.
var NetBirdPeers func(ctx context.Context, profileID string, background bool) (json.RawMessage, error)

// NetBird lists the peers of a NetBird network as seen by the app's own
// NetBird peer: no management API token, the embedded client's network
// map is the source. So the list holds what this peer may reach (the
// NetBird policies decide), and no OS or group data.
//
// Config:
//
//	network_profile_id  the NetBird network profile (required); its
//	                    tunnel is also how the entries are reached
//
// A peer the management server lists offline is "stopped", so the
// folder's "hide stopped" filter drops it.
type NetBird struct{}

func (NetBird) Name() string { return "netbird" }

// netbirdPeer is one entry of the helper's peers event (PROTOCOL.md).
type netbirdPeer struct {
	Name       string `json:"name"`
	FQDN       string `json:"fqdn"`
	IP         string `json:"ip"`
	IPv6       string `json:"ipv6"`
	Online     bool   `json:"online"`
	Connected  bool   `json:"connected"`
	SSH        bool   `json:"ssh"`
	SSHHostKey string `json:"ssh_host_key"`
	Version    string `json:"version"`
}

func (NetBird) Fetch(ctx context.Context, cfg map[string]any) ([]Entry, error) {
	id, _ := cfg["network_profile_id"].(string)
	if id == "" || id == networkDirectSentinel {
		return nil, fmt.Errorf("pick the NetBird network profile whose peers to list")
	}
	if NetBirdPeers == nil {
		return nil, fmt.Errorf("NetBird peers are not available in this build")
	}
	background, _ := cfg[backgroundRefreshKey].(bool)
	raw, err := NetBirdPeers(ctx, id, background)
	if err != nil {
		return nil, err
	}
	return netbirdEntries(raw)
}

func netbirdEntries(raw json.RawMessage) ([]Entry, error) {
	var peers []netbirdPeer
	if err := json.Unmarshal(raw, &peers); err != nil {
		return nil, fmt.Errorf("NetBird peer list: %w", err)
	}
	out := make([]Entry, 0, len(peers))
	for _, p := range peers {
		// The overlay IP is the address: it dials through the tunnel's
		// SOCKS proxy with no DNS involved, and NetBird keeps a peer's
		// IP for its lifetime. The FQDN is the stable identity.
		host := p.IP
		if host == "" {
			host = p.FQDN
		}
		ext := strings.ToLower(p.FQDN)
		if ext == "" {
			ext = p.IP
		}
		if host == "" || ext == "" {
			continue
		}
		name := p.Name
		if name == "" {
			name = host
		}
		status := "stopped"
		if p.Online {
			status = "running"
		}
		var tags []string
		if p.SSH {
			tags = append(tags, "netbird-ssh")
		}
		rawEntry, _ := json.Marshal(p)
		out = append(out, Entry{
			ExternalID: ext,
			Name:       name,
			Hostname:   host,
			Kind:       KindServer,
			Status:     status,
			Tags:       tags,
			Raw:        rawEntry,
		})
	}
	return out, nil
}
