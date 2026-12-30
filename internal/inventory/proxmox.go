// Proxmox VE dynamic inventory provider.
//
// Config (`config_json` on `dynamic_folders`):
//
//   {
//     "base_url": "https://pve.example.com:8006",
//     "api_token_id": "user@pam!sshtool",    // user@realm!tokenid
//     "api_token_secret": "...",             // raw UUID secret
//     "insecure_skip_verify": false,
//     "include_hosts": true,
//     "include_guests": true,
//     "hostname_source": "name" | "guest_ip",   // default "name"
//     "ip_subnet": "10.0.0.0/24",              // guest_ip only, optional
//     "tag_whitelist": ["prod","staging"],
//     "tag_blacklist": ["deprecated"]
//   }
//
// The cluster /cluster/resources endpoint returns every VM, LXC and
// node from the whole cluster in one request. With proxmox sitting
// behind a load balancer the user only needs the LB URL - wherever
// the request lands, the response is cluster-wide. No per-node
// failover logic required in the app.

package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

type Proxmox struct{}

func (Proxmox) Name() string { return "proxmox" }

func (Proxmox) Fetch(ctx context.Context, cfg map[string]any) ([]Entry, error) {
	baseURL, _ := cfg["base_url"].(string)
	tokenID, _ := cfg["api_token_id"].(string)
	tokenSecret, _ := cfg["api_token_secret"].(string)
	insecure, _ := cfg["insecure_skip_verify"].(bool)
	includeHosts, _ := cfg["include_hosts"].(bool)
	includeGuests, _ := cfg["include_guests"].(bool)
	hostSource, _ := cfg["hostname_source"].(string)
	subnetStr, _ := cfg["ip_subnet"].(string)
	if baseURL == "" || tokenID == "" || tokenSecret == "" {
		return nil, fmt.Errorf("proxmox: base_url + api_token_id + api_token_secret required")
	}
	// Check the URL before the token is put on the wire: every request to
	// this host carries the API token in an Authorization header, so a
	// malformed or surprising base_url is a credential-disclosure question,
	// not just a connection error. See proxmox_url.go.
	info, err := ValidateProxmoxBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("proxmox: %w", err)
	}

	var subnet *net.IPNet
	if hostSource == ProxmoxHostnameGuestIP {
		if subnet, err = ParseProxmoxSubnet(subnetStr); err != nil {
			return nil, fmt.Errorf("proxmox: %w", err)
		}
	}

	url := info.Normalized + "/api2/json/cluster/resources"

	client, err := httpClient(cfg, 15*time.Second, insecure)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	// Proxmox token auth: "PVEAPIToken=USER@REALM!TOKENID=SECRET".
	auth := "PVEAPIToken=" + tokenID + "=" + tokenSecret
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("proxmox: GET %s returned %d", url, resp.StatusCode)
	}

	var payload struct {
		Data []struct {
			Type    string  `json:"type"` // "node" | "qemu" | "lxc" | "storage" | "pool"
			Name    string  `json:"name"` // node uses name; guests use this too for VM name
			Node    string  `json:"node"` // hosting node (guests only)
			VMID    int64   `json:"vmid"` // guest id
			Status  string  `json:"status"`
			Tags    string  `json:"tags"`    // semicolon-separated
			MaxCPU  int64   `json:"maxcpu"`  // configured vCPUs
			MaxMem  int64   `json:"maxmem"`  // bytes
			MaxDisk int64   `json:"maxdisk"` // bytes
			CPU     float64 `json:"cpu"`     // current load 0..1
			Mem     int64   `json:"mem"`     // bytes in use
			Disk    int64   `json:"disk"`    // bytes in use
			Uptime  int64   `json:"uptime"`  // seconds
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("proxmox: decode response: %w", err)
	}

	out := make([]Entry, 0, len(payload.Data))
	var ipRefs []proxmoxGuestRef
	var nodeIPs map[string]string
	var nodeErr error
	if hostSource == ProxmoxHostnameGuestIP && includeHosts {
		nodeIPs, nodeErr = fetchProxmoxNodeIPs(ctx, client, info.Normalized, auth)
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("proxmox: node addresses: %w", err)
		}
	}
	for _, r := range payload.Data {
		switch r.Type {
		case "node":
			if !includeHosts {
				continue
			}
			raw, _ := json.Marshal(r)
			hostname := r.Node // FQDN per user's DNS setup
			unknown := errors.Is(nodeErr, errProxmoxNoAnswer)
			if ip := usableProxmoxNodeIP(nodeIPs[r.Node], subnet); ip != "" {
				hostname = ip
			} else if subnet != nil && hostSource == ProxmoxHostnameGuestIP {
				ip, err := fetchProxmoxNodeSubnetIP(ctx, client, info.Normalized, auth, r.Node, subnet)
				if ip != "" {
					hostname, unknown = ip, false
				} else if errors.Is(err, errProxmoxNoAnswer) {
					unknown = true
				}
			}
			out = append(out, Entry{
				ExternalID: "node:" + r.Node,
				Name:       r.Node,
				Hostname:   hostname,
				Kind:       KindHost,
				Status:     r.Status,
				Tags:       splitProxmoxTags(r.Tags),
				Raw:        raw,

				AddressUnknown: unknown,
			})
		case "qemu", "lxc":
			if !includeGuests {
				continue
			}
			raw, _ := json.Marshal(r)
			kind := KindGuestVM
			if r.Type == "lxc" {
				kind = KindGuestLXC
			}
			id := fmt.Sprintf("%s:%d", r.Type, r.VMID)
			name := r.Name
			if name == "" {
				name = fmt.Sprintf("%s-%d", r.Type, r.VMID)
			}
			out = append(out, Entry{
				ExternalID: id,
				Name:       name,
				Hostname:   name, // default source: VM name == FQDN in DNS
				Kind:       kind,
				Status:     r.Status,
				Tags:       splitProxmoxTags(r.Tags),
				Raw:        raw,
			})
			if hostSource == ProxmoxHostnameGuestIP && r.Status == "running" && r.Node != "" {
				ipRefs = append(ipRefs, proxmoxGuestRef{idx: len(out) - 1, typ: r.Type, node: r.Node, vmid: r.VMID})
			}
		}
	}
	if len(ipRefs) > 0 {
		if err := resolveProxmoxGuestIPs(ctx, client, info.Normalized, auth, subnet, out, ipRefs); err != nil {
			return nil, fmt.Errorf("proxmox: guest addresses: %w", err)
		}
	}
	return out, nil
}

// splitProxmoxTags parses the semicolon-separated tag string proxmox
// returns. Empty input → empty slice (not nil) so JSON serialises to
// [] not null.
func splitProxmoxTags(s string) []string {
	out := []string{}
	if s == "" {
		return out
	}
	for _, t := range strings.Split(s, ";") {
		t = strings.TrimSpace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}
