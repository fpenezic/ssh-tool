package inventory

// Guest IP lookup for the Proxmox provider's "guest_ip" hostname source.
//
// /cluster/resources carries no addresses, so each running guest costs one
// more request: the QEMU guest agent for VMs, the container's interface list
// for LXC. A guest the lookup cannot answer for (agent not installed, token
// without the privilege, stopped, timeout) keeps its name as the hostname -
// the same thing the "name" source does - so turning the option on never
// loses an entry.
//
// Nodes take the address /cluster/status reports for them (one request for
// the whole cluster): the node's own address from /etc/hosts on a single
// node, the corosync ring address on a cluster. When a preferred subnet is
// set and that address is outside it (a public address in /etc/hosts, a
// separate corosync network), the node's own interface list
// (/nodes/{node}/network) is asked for an address inside the subnet - an
// internal bridge, say. Nothing there keeps the name.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// ProxmoxHostnameName connects to the guest's name (DNS resolves it).
	ProxmoxHostnameName = "name"
	// ProxmoxHostnameGuestIP connects to an address the guest reports.
	ProxmoxHostnameGuestIP = "guest_ip"

	proxmoxIPWorkers = 8
	proxmoxIPTimeout = 5 * time.Second
)

// proxmoxIface is one interface as either endpoint reports it. The agent
// fills IPAddresses; the LXC endpoint fills Inet (CIDR) and, on newer PVE,
// IPAddresses as well.
type proxmoxIface struct {
	Name        string `json:"name"`
	Inet        string `json:"inet"`
	IPAddresses []struct {
		Addr string `json:"ip-address"`
		Type string `json:"ip-address-type"`
	} `json:"ip-addresses"`
}

// proxmoxGuestRef names one guest whose address is looked up.
type proxmoxGuestRef struct {
	idx  int // index into the entries slice
	typ  string
	node string
	vmid int64
}

// resolveProxmoxGuestIPs replaces Hostname on the referenced entries with an
// address the guest reports, in parallel with a small worker pool. A failed
// guest lookup leaves that entry as it is, and one that got no answer twice
// marks the address unknown; a cancelled refresh returns the
// context's error, so a half-resolved list (names where addresses were) is
// never stored as a successful refresh.
func resolveProxmoxGuestIPs(ctx context.Context, client *http.Client, base, auth string, subnet *net.IPNet, out []Entry, refs []proxmoxGuestRef) error {
	jobs := make(chan proxmoxGuestRef)
	var wg sync.WaitGroup
	workers := proxmoxIPWorkers
	if len(refs) < workers {
		workers = len(refs)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ref := range jobs {
				ifaces, err := fetchProxmoxIfaces(ctx, client, base, auth, ref)
				if err != nil {
					// A refusal, or an agent that does not run, is an answer.
					out[ref.idx].AddressUnknown = errors.Is(err, errProxmoxNoAnswer)
					continue
				}
				if ip := pickProxmoxGuestIP(ifaces, subnet); ip != "" {
					out[ref.idx].Hostname = ip // each worker writes its own index
				}
			}
		}()
	}
	for _, r := range refs {
		select {
		case jobs <- r:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	return ctx.Err()
}

// fetchProxmoxNodeIPs returns node name -> address from /cluster/status. The
// nodes keep their names when it fails; errProxmoxNoAnswer as above.
func fetchProxmoxNodeIPs(ctx context.Context, client *http.Client, base, auth string) (map[string]string, error) {
	out := map[string]string{}
	b, err := proxmoxGet(ctx, client, base+"/api2/json/cluster/status", auth)
	if err != nil {
		return out, err
	}
	var p struct {
		Data []struct {
			Type string `json:"type"`
			Name string `json:"name"`
			IP   string `json:"ip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return out, err
	}
	for _, d := range p.Data {
		if d.Type == "node" && d.Name != "" && d.IP != "" {
			out[d.Name] = d.IP
		}
	}
	return out, nil
}

// fetchProxmoxNodeSubnetIP returns the first active IPv4 address in the
// node's network configuration that lies inside subnet, or "" (failure,
// missing Sys.Audit (plus SDN.Audit on PVE 8.4), nothing inside). One
// request per node, only for nodes whose /cluster/status address missed
// the subnet.
func fetchProxmoxNodeSubnetIP(ctx context.Context, client *http.Client, base, auth, node string, subnet *net.IPNet) (string, error) {
	b, err := proxmoxGet(ctx, client, base+"/api2/json/nodes/"+url.PathEscape(node)+"/network", auth)
	if err != nil {
		return "", err
	}
	var p struct {
		Data []struct {
			Iface   string `json:"iface"`
			Address string `json:"address"`
			CIDR    string `json:"cidr"`
			Active  int    `json:"active"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return "", err
	}
	for _, d := range p.Data {
		if d.Active != 1 {
			continue
		}
		addr := d.Address
		if addr == "" && d.CIDR != "" {
			addr, _, _ = strings.Cut(d.CIDR, "/")
		}
		if ip := usableProxmoxNodeIP(addr, subnet); ip != "" {
			return ip, nil
		}
	}
	return "", nil
}

// usableProxmoxNodeIP applies the guest rules to a node address: IPv4,
// not loopback / link-local, inside the subnet when one is set. Empty when
// the node should keep its name.
func usableProxmoxNodeIP(s string, subnet *net.IPNet) string {
	ip := net.ParseIP(strings.TrimSpace(s)).To4()
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return ""
	}
	if subnet != nil && !subnet.Contains(ip) {
		return ""
	}
	return ip.String()
}

// errProxmoxNoAnswer: a question got no answer, as opposed to one that says
// there is no address (no agent, a privilege that is missing).
var errProxmoxNoAnswer = errors.New("no answer")

// proxmoxGet asks for one thing, and once more when nothing comes back. Not after
// a timeout: many guests on a node that hangs would take twice as long.
func proxmoxGet(ctx context.Context, client *http.Client, u, auth string) ([]byte, error) {
	b, err := proxmoxGetOnce(ctx, client, u, auth)
	if errors.Is(err, errProxmoxNoAnswer) && !errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		b, err = proxmoxGetOnce(ctx, client, u, auth)
	}
	return b, err
}

func proxmoxGetOnce(ctx context.Context, client *http.Client, u, auth string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, proxmoxIPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProxmoxNoAnswer, err)
	}
	defer resp.Body.Close()
	// 595 to 599: the node that was asked could not reach the other one.
	if c := resp.StatusCode; c >= 502 && c <= 504 || c >= 595 && c <= 599 {
		return nil, fmt.Errorf("%w: status %d", errProxmoxNoAnswer, c)
	} else if c != 200 {
		// The guest agent is busy: said in the status line, which HTTP/2 does
		// not have, or in the body.
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		if c == 500 && strings.Contains(resp.Status+string(b), "timeout") {
			return nil, fmt.Errorf("%w: %w", errProxmoxNoAnswer, context.DeadlineExceeded)
		}
		return nil, fmt.Errorf("status %d", c)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil { // cut off on the way
		return nil, fmt.Errorf("%w: %w", errProxmoxNoAnswer, err)
	}
	if !json.Valid(b) { // empty, or only a part of it
		return nil, fmt.Errorf("%w: the answer is incomplete", errProxmoxNoAnswer)
	}
	return b, nil
}

func fetchProxmoxIfaces(ctx context.Context, client *http.Client, base, auth string, ref proxmoxGuestRef) ([]proxmoxIface, error) {
	node := url.PathEscape(ref.node)
	var u string
	if ref.typ == "lxc" {
		u = fmt.Sprintf("%s/api2/json/nodes/%s/lxc/%d/interfaces", base, node, ref.vmid)
	} else {
		u = fmt.Sprintf("%s/api2/json/nodes/%s/qemu/%d/agent/network-get-interfaces", base, node, ref.vmid)
	}
	b, err := proxmoxGet(ctx, client, u, auth)
	if err != nil {
		return nil, err
	}
	return parseProxmoxIfaces(ref.typ, bytes.NewReader(b))
}

func parseProxmoxIfaces(typ string, body io.Reader) ([]proxmoxIface, error) {
	if typ == "lxc" {
		var p struct {
			Data []proxmoxIface `json:"data"`
		}
		if err := json.NewDecoder(body).Decode(&p); err != nil {
			return nil, err
		}
		return p.Data, nil
	}
	var p struct {
		Data struct {
			Result []proxmoxIface `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(body).Decode(&p); err != nil {
		return nil, err
	}
	return p.Data.Result, nil
}

// skipProxmoxIface reports interfaces whose addresses are never the one to
// SSH to: loopback and the bridges container runtimes create inside a guest.
func skipProxmoxIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, p := range []string{"docker", "br-", "veth", "cni", "flannel", "cali", "virbr", "podman", "lxcbr", "lxdbr"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// pickProxmoxGuestIP returns the address to connect to: with a subnet, the
// first IPv4 inside it (empty when none is); without, the first usable IPv4
// in the order the guest lists its interfaces. IPv6 is not picked: a guest
// with only IPv6 keeps its name. The interface-name heuristic only applies
// without a subnet: an explicit subnet is the user's own answer, and a LAN
// bridge in the guest (br-lan, say) can carry exactly that address.
func pickProxmoxGuestIP(ifaces []proxmoxIface, subnet *net.IPNet) string {
	for _, ifc := range ifaces {
		if subnet == nil && skipProxmoxIface(ifc.Name) {
			continue
		}
		var cands []string
		for _, a := range ifc.IPAddresses {
			if a.Type == "" || a.Type == "ipv4" {
				cands = append(cands, a.Addr)
			}
		}
		if ifc.Inet != "" {
			cands = append(cands, strings.SplitN(ifc.Inet, "/", 2)[0])
		}
		for _, c := range cands {
			ip := net.ParseIP(strings.TrimSpace(c)).To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			if subnet != nil && !subnet.Contains(ip) {
				continue
			}
			return ip.String()
		}
	}
	return ""
}

// ParseProxmoxSubnet reads the optional preferred-subnet setting. Empty
// means no preference.
func ParseProxmoxSubnet(s string) (*net.IPNet, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		return nil, fmt.Errorf("preferred subnet %q: want CIDR like 10.0.0.0/24", s)
	}
	return n, nil
}
