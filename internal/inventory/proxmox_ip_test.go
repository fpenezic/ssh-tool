package inventory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPickProxmoxGuestIP(t *testing.T) {
	agent := `{"data":{"result":[
		{"name":"lo","ip-addresses":[{"ip-address":"127.0.0.1","ip-address-type":"ipv4"}]},
		{"name":"docker0","ip-addresses":[{"ip-address":"172.17.0.1","ip-address-type":"ipv4"}]},
		{"name":"eth0","ip-addresses":[
			{"ip-address":"fe80::1","ip-address-type":"ipv6"},
			{"ip-address":"169.254.3.4","ip-address-type":"ipv4"},
			{"ip-address":"192.168.1.20","ip-address-type":"ipv4"}]},
		{"name":"eth1","ip-addresses":[{"ip-address":"10.0.5.7","ip-address-type":"ipv4"}]}
	]}}`
	ifaces, err := parseProxmoxIfaces("qemu", strings.NewReader(agent))
	if err != nil {
		t.Fatal(err)
	}
	if got := pickProxmoxGuestIP(ifaces, nil); got != "192.168.1.20" {
		t.Fatalf("no subnet: got %q", got)
	}
	sn, _ := ParseProxmoxSubnet("10.0.5.0/24")
	if got := pickProxmoxGuestIP(ifaces, sn); got != "10.0.5.7" {
		t.Fatalf("subnet: got %q", got)
	}
	other, _ := ParseProxmoxSubnet("10.9.0.0/16")
	if got := pickProxmoxGuestIP(ifaces, other); got != "" {
		t.Fatalf("no match in subnet: got %q", got)
	}

	bridged := `{"data":{"result":[
		{"name":"docker0","ip-addresses":[{"ip-address":"172.17.0.1","ip-address-type":"ipv4"}]},
		{"name":"br-lan","ip-addresses":[{"ip-address":"10.0.0.10","ip-address-type":"ipv4"}]}]}}`
	bi, _ := parseProxmoxIfaces("qemu", strings.NewReader(bridged))
	if got := pickProxmoxGuestIP(bi, nil); got != "" {
		t.Fatalf("bridges without subnet: got %q", got)
	}
	lan, _ := ParseProxmoxSubnet("10.0.0.0/24")
	if got := pickProxmoxGuestIP(bi, lan); got != "10.0.0.10" {
		t.Fatalf("subnet on a LAN bridge: got %q", got)
	}

	lxc := `{"data":[{"name":"lo","inet":"127.0.0.1/8"},{"name":"eth0","inet":"10.1.1.9/24","inet6":"fd00::9/64"}]}`
	li, err := parseProxmoxIfaces("lxc", strings.NewReader(lxc))
	if err != nil {
		t.Fatal(err)
	}
	if got := pickProxmoxGuestIP(li, nil); got != "10.1.1.9" {
		t.Fatalf("lxc: got %q", got)
	}

	if _, err := ParseProxmoxSubnet("10.0.0.0"); err == nil {
		t.Fatal("bare address accepted as subnet")
	}
}

func TestProxmoxFetchGuestIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api2/json/cluster/status":
			w.Write([]byte(`{"data":[{"type":"cluster","name":"c"},{"type":"node","name":"pve1","ip":"10.0.0.2"}]}`))
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[
				{"type":"node","node":"pve1","name":"pve1","status":"online"},
				{"type":"qemu","node":"pve1","vmid":100,"name":"web","status":"running"},
				{"type":"qemu","node":"pve1","vmid":101,"name":"noagent","status":"running"},
				{"type":"qemu","node":"pve1","vmid":102,"name":"off","status":"stopped"},
				{"type":"lxc","node":"pve1","vmid":200,"name":"ct","status":"running"}]}`))
		case "/api2/json/nodes/pve1/qemu/100/agent/network-get-interfaces":
			w.Write([]byte(`{"data":{"result":[{"name":"ens18","ip-addresses":[{"ip-address":"10.0.0.10","ip-address-type":"ipv4"}]}]}}`))
		case "/api2/json/nodes/pve1/lxc/200/interfaces":
			w.Write([]byte(`{"data":[{"name":"eth0","inet":"10.0.0.20/24"}]}`))
		case "/api2/json/nodes/pve1/qemu/102/agent/network-get-interfaces":
			t.Errorf("stopped guest queried")
			w.WriteHeader(500)
		default: // 101: agent not running
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()

	base := map[string]any{
		"base_url":         srv.URL,
		"api_token_id":     "u@pve!t",
		"api_token_secret": "s",
		"include_hosts":    true,
		"include_guests":   true,
	}
	hosts := func(cfg map[string]any) map[string]string {
		es, err := Proxmox{}.Fetch(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, e := range es {
			m[e.Name] = e.Hostname
		}
		return m
	}

	got := hosts(base)
	if got["web"] != "web" || got["ct"] != "ct" {
		t.Fatalf("default source changed hostnames: %v", got)
	}

	cfg := map[string]any{}
	for k, v := range base {
		cfg[k] = v
	}
	cfg["hostname_source"] = ProxmoxHostnameGuestIP
	got = hosts(cfg)
	want := map[string]string{"pve1": "10.0.0.2", "web": "10.0.0.10", "noagent": "noagent", "off": "off", "ct": "10.0.0.20"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q want %q", k, got[k], v)
		}
	}

	es, err := Proxmox{}.Fetch(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.AddressUnknown { // no agent, or off: that is an answer
			t.Errorf("%s: address unknown", e.Name)
		}
	}

	cfg["ip_subnet"] = "10.9.0.0/16" // nothing inside: every entry keeps its name
	got = hosts(cfg)
	if got["pve1"] != "pve1" || got["web"] != "web" {
		t.Errorf("subnet without a match: %v", got)
	}

	cfg["ip_subnet"] = "nonsense"
	if _, err := (Proxmox{}).Fetch(context.Background(), cfg); err == nil {
		t.Fatal("bad subnet accepted")
	}
}

func TestProxmoxFetchGuestIPCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api2/json/cluster/resources" {
			w.Write([]byte(`{"data":[{"type":"qemu","node":"n","vmid":1,"name":"a","status":"running"}]}`))
			return
		}
		cancel() // the refresh is cancelled while a guest lookup is in flight
		w.WriteHeader(500)
	}))
	defer srv.Close()
	_, err := Proxmox{}.Fetch(ctx, map[string]any{
		"base_url": srv.URL, "api_token_id": "u@pve!t", "api_token_secret": "s",
		"include_guests": true, "hostname_source": ProxmoxHostnameGuestIP,
	})
	if err == nil {
		t.Fatal("cancelled refresh reported success")
	}
}

// A node whose /cluster/status address is outside the preferred subnet (a
// public address in /etc/hosts) takes an address inside it from its own
// interface list; an inactive interface does not count, and a node with
// nothing inside keeps its name.
func TestProxmoxNodeIPFromInterfaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api2/json/cluster/status":
			w.Write([]byte(`{"data":[{"type":"node","name":"pve1","ip":"203.0.113.9"},{"type":"node","name":"pve2","ip":"203.0.113.10"}]}`))
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[
				{"type":"node","node":"pve1","name":"pve1","status":"online"},
				{"type":"node","node":"pve2","name":"pve2","status":"online"}]}`))
		case "/api2/json/nodes/pve1/network":
			w.Write([]byte(`{"data":[
				{"iface":"vmbr0","address":"203.0.113.9","cidr":"203.0.113.9/24","active":1},
				{"iface":"vmbr9","cidr":"10.20.0.7/24","active":0},
				{"iface":"vmbr1","cidr":"10.20.0.1/24","active":1}]}`))
		case "/api2/json/nodes/pve2/network":
			w.Write([]byte(`{"data":[{"iface":"vmbr0","address":"203.0.113.10","active":1}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	es, err := Proxmox{}.Fetch(context.Background(), map[string]any{
		"base_url":         srv.URL,
		"api_token_id":     "u@pve!t",
		"api_token_secret": "s",
		"include_hosts":    true,
		"hostname_source":  ProxmoxHostnameGuestIP,
		"ip_subnet":        "10.20.0.0/24",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range es {
		got[e.Name] = e.Hostname
	}
	if got["pve1"] != "10.20.0.1" {
		t.Fatalf("pve1: got %q, want the vmbr1 address", got["pve1"])
	}
	if got["pve2"] != "pve2" {
		t.Fatalf("pve2: got %q, want its name", got["pve2"])
	}
}

// A question that gets no answer is asked again, and an address that stays unknown
// is marked so; a refusal is an answer.
func TestProxmoxAddressUnknown(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.URL.Path]++
		n := asked[r.URL.Path]
		mu.Unlock()
		cut := func() {
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		}
		switch r.URL.Path {
		case "/api2/json/cluster/status":
			cut()
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[
				{"type":"node","node":"pve1","status":"online"},
				{"type":"qemu","node":"pve1","vmid":1,"name":"once","status":"running"},
				{"type":"qemu","node":"pve1","vmid":2,"name":"cut","status":"running"},
				{"type":"qemu","node":"pve1","vmid":3,"name":"gone","status":"running"},
				{"type":"qemu","node":"pve1","vmid":4,"name":"refused","status":"running"},
				{"type":"qemu","node":"pve1","vmid":5,"name":"busy","status":"running"},
				{"type":"qemu","node":"pve1","vmid":6,"name":"partial","status":"running"},
				{"type":"qemu","node":"pve1","vmid":7,"name":"busy2","status":"running"}]}`))
		case "/api2/json/nodes/pve1/qemu/7/agent/network-get-interfaces":
			w.WriteHeader(500)
			w.Write([]byte(`{"data":null,"message":"VM 7 qmp command failed - got timeout"}`))
		case "/api2/json/nodes/pve1/qemu/6/agent/network-get-interfaces":
			w.Write([]byte(`{"data":{"result":[`))
		case "/api2/json/nodes/pve1/network":
			w.Write([]byte(`{"data":[{"iface":"vmbr1","address":"10.0.0.99","active":1}]}`))
		case "/api2/json/nodes/pve1/qemu/5/agent/network-get-interfaces":
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Write([]byte("HTTP/1.1 500 VM 5 qmp command 'guest-network-get-interfaces' failed - got timeout\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			c.Close()
		case "/api2/json/nodes/pve1/qemu/1/agent/network-get-interfaces":
			if n == 1 {
				cut()
				return
			}
			w.Write([]byte(`{"data":{"result":[{"name":"ens18","ip-addresses":[{"ip-address":"10.0.0.10","ip-address-type":"ipv4"}]}]}}`))
		case "/api2/json/nodes/pve1/qemu/2/agent/network-get-interfaces":
			cut()
		case "/api2/json/nodes/pve1/qemu/3/agent/network-get-interfaces":
			w.WriteHeader(595)
		default:
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	es, err := Proxmox{}.Fetch(context.Background(), map[string]any{"base_url": srv.URL, "api_token_id": "u@pve!t", "api_token_secret": "s",
		"include_hosts": true, "include_guests": true, "hostname_source": ProxmoxHostnameGuestIP, "ip_subnet": "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	unknown := map[string]bool{"pve1": false, "once": false, "cut": true, "gone": true, "refused": false, "busy": true, "partial": true, "busy2": true}
	for _, e := range es {
		if e.AddressUnknown != unknown[e.Name] {
			t.Errorf("%s: unknown %v", e.Name, e.AddressUnknown)
		}
		if e.Name == "pve1" && e.Hostname != "10.0.0.99" {
			t.Errorf("the node's own answer is not taken: %q", e.Hostname)
		}
		if e.Name == "once" && e.Hostname != "10.0.0.10" {
			t.Errorf("asked once only: %q", e.Hostname)
		}
	}
	if len(es) != len(unknown) {
		t.Errorf("%d entries", len(es))
	}
}
