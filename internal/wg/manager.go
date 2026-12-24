package wg

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Tunnel is one live userspace WireGuard device + its netstack.
type Tunnel struct {
	ProfileID string
	Name      string // profile display name, for logs / UI
	dev       *device.Device
	tnet      *netstack.Net
	dns       []netip.Addr
	routes    []peerRoute
	search    []string // the profile's search domains, for short names
	startedAt time.Time

	mu        sync.Mutex
	silent    *silentMark // a peer that a dial found dead, until it is heard again
	onSilence func()
}

// silentMark is a peer that did not answer and what was heard of it till then.
type silentMark struct {
	peer string
	was  Status
}

// markSilent remembers a dead peer for the status, and tells it once.
func (t *Tunnel) markSilent(peer string, st Status) {
	t.isSilent() // drops a mark of a peer heard since
	t.mu.Lock()
	first := t.silent == nil
	if first || t.silent.peer != peer {
		t.silent = &silentMark{peer: peer, was: st}
	}
	tell := t.onSilence
	t.mu.Unlock()
	if first && tell != nil {
		go tell()
	}
}

// isSilent reports whether the peer a dial found dead is still quiet.
func (t *Tunnel) isSilent() bool {
	for {
		t.mu.Lock()
		m := t.silent
		t.mu.Unlock()
		if m == nil {
			return false
		}
		if !t.statusOf(m.peer).heardSince(m.was) {
			return true
		}
		t.mu.Lock()
		if t.silent == m {
			t.silent = nil
		}
		t.mu.Unlock()
		// Round again: another dial may have marked another peer meanwhile.
	}
}

// DialContext dials host:port through the tunnel. Hostnames resolve
// via the profile's DNS servers inside the tunnel (netstack's own
// resolver); without DNS in the profile only IP literals work. A short
// name (no dot) is tried in the profile's search domains first, in
// order, as resolv.conf would; then as written.
//
// A dial that timed out while the peer is silent comes back as *SilentError.
func (t *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	var went []netip.Addr // the addresses that were dialled
	asked := t.askWhenSlow(ctx)
	c, err := t.dial(ctx, network, addr, &went)
	quiet := asked.stop()
	if err != nil && timedOut(err) {
		// Only the peer the packets went to counts: another one may answer,
		// and an address no peer carries never leaves this machine.
		if peer, st, silent := t.silentPeer(went, quiet); silent {
			t.markSilent(peer, st)
			return nil, &SilentError{Name: t.Name, RxBytes: st.RxBytes, LastHandshake: st.LastHandshake, Err: err}
		}
	}
	return c, err
}

// handshakeFresh is how old the last handshake may be on a tunnel in use:
// WireGuard makes a new one every two minutes and drops the keys after three.
const handshakeFresh = 3 * time.Minute

// SilentError is a dial that got nowhere because the VPN's own peer does not
// answer: the host behind it was never reached, and is not to blame.
type SilentError struct {
	Name          string
	RxBytes       int64
	LastHandshake int64 // unix seconds, 0 = never
	Err           error
}

func (e *SilentError) Error() string {
	since := fmt.Sprintf("%d B received", e.RxBytes)
	if e.LastHandshake > 0 {
		since = "last answer " + time.Unix(e.LastHandshake, 0).Format("15:04")
	}
	return fmt.Sprintf("VPN %q did not answer (%s): %v", e.Name, since, e.Err)
}

func (e *SilentError) Unwrap() error { return e.Err }

const (
	askAfter = 4 * time.Second // when a dial is slow: a lookup in the tunnel gives up after ten
	// What an answer gets, or the silence says nothing: the device repeats a
	// lost request after RekeyTimeout and a bit.
	askLeast = device.RekeyTimeout + 500*time.Millisecond
)

// asking is the question to the peers of a slow dial: a new handshake. A peer
// that lives answers it at once. Data alone does not tell: a peer in front of a
// dead host has nothing to send back either, its keepalive takes ten seconds.
type asking struct {
	t     *Tunnel
	timer *time.Timer

	mu    sync.Mutex
	since time.Time
	asked map[string]Status // as they were when asked
	mute  map[string]bool   // could not even be sent to: this machine is offline
	over  bool              // the dial ended, a timer that fires now does nothing
}

func (t *Tunnel) askWhenSlow(ctx context.Context) *asking {
	a := &asking{t: t}
	wait := askAfter
	if dl, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(dl)-askLeast-500*time.Millisecond)
	}
	a.over = wait < 0 // no time to judge an answer
	a.timer = time.AfterFunc(max(wait, 0), a.ask)
	return a
}

func (a *asking) ask() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.over {
		return
	}
	a.asked, a.mute = map[string]Status{}, map[string]bool{}
	for _, r := range a.t.routes {
		if _, done := a.asked[r.peer]; done {
			continue
		}
		st := a.t.statusOf(r.peer)
		// The device sends no second handshake this soon.
		if time.Since(time.Unix(st.LastHandshake, 0)) < device.RekeyTimeout+time.Second {
			continue
		}
		var key device.NoisePublicKey
		if key.FromHex(r.peer) != nil {
			continue
		}
		if p := a.t.dev.LookupPeer(key); p != nil {
			a.mute[r.peer] = p.SendHandshakeInitiation(false) != nil
			a.asked[r.peer] = st
		}
	}
	a.since = time.Now()
}

// stop ends the watch and returns the peers that were asked and stayed silent,
// as they were then.
func (a *asking) stop() map[string]Status {
	a.timer.Stop()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.over = true
	quiet := map[string]Status{}
	waited := time.Since(a.since) >= askLeast
	for peer, before := range a.asked {
		if !waited && !a.mute[peer] {
			continue
		}
		if now := a.t.statusOf(peer); !now.heardSince(before) {
			quiet[peer] = now
		}
	}
	return quiet
}

// timedOut also reads the text: netstack's own timeouts are plain errors.
func timedOut(err error) bool {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "i/o timeout") || strings.Contains(s, "timed out")
}

func (t *Tunnel) dial(ctx context.Context, network, addr string, went *[]netip.Addr) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return t.tnet.DialContext(ctx, network, addr)
	}
	if len(t.search) == 0 || strings.Contains(host, ".") || strings.Contains(host, ":") || strings.EqualFold(host, "localhost") {
		return t.dialName(ctx, network, host, port, went)
	}
	for _, d := range t.search {
		c, err := t.dialName(ctx, network, host+"."+d, port, went)
		if err == nil {
			return c, nil
		}
		// Only a name that does not exist moves on, as in resolv.conf: a
		// name that resolves is the host, and a refused or timed-out dial
		// to it is that host's error, never a reason to try a same-named
		// host in the next domain.
		var dnsErr *net.DNSError
		if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound || ctx.Err() != nil {
			return nil, err
		}
	}
	return t.dialName(ctx, network, host, port, went)
}

// dialName is netstack's DialContext in two steps, so that went holds the
// addresses the name stands for; none when its lookup failed.
func (t *Tunnel) dialName(ctx context.Context, network, host, port string, went *[]netip.Addr) (net.Conn, error) {
	*went = nil
	names, err := t.tnet.LookupContextHost(ctx, host)
	if err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	for _, n := range names {
		if ip, err := netip.ParseAddr(n); err == nil {
			*went = append(*went, ip)
		}
	}
	var first error
	for i, n := range names {
		one, cancel := ctx, context.CancelFunc(func() {})
		if dl, ok := ctx.Deadline(); ok && i < len(names)-1 {
			// A share of the time for each address, two seconds at least.
			one, cancel = context.WithTimeout(ctx, max(time.Until(dl)/time.Duration(len(names)-i), 2*time.Second))
		}
		c, err := t.tnet.DialContext(one, network, net.JoinHostPort(n, port))
		cancel()
		if err == nil {
			return c, nil
		}
		if first == nil {
			first = err
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()} // not a timeout, whatever came before
		}
		if ctx.Err() != nil {
			break
		}
	}
	if first == nil {
		first = &net.OpError{Op: "dial", Net: network, Err: errors.New("the name has no address")}
	}
	return nil, first
}

// Status is a point-in-time snapshot for the UI, parsed from the
// device's UAPI dump.
type Status struct {
	ProfileID     string `json:"profile_id"`
	Running       bool   `json:"running"`
	StartedAt     int64  `json:"started_at"` // unix seconds, 0 when not running
	LastHandshake int64  `json:"last_handshake"`
	RxBytes       int64  `json:"rx_bytes"`
	TxBytes       int64  `json:"tx_bytes"`
	// Peers is only reported by helper-backed tunnels (NetBird):
	// connected remote peer count. Always 0 for plain WireGuard.
	Peers int `json:"peers,omitempty"`
	// Silent: the last dial that needed it found the peer dead, and nothing
	// was heard from it since.
	Silent bool `json:"silent,omitempty"`
}

func (s Status) heardSince(before Status) bool {
	return s.RxBytes != before.RxBytes || s.LastHandshake != before.LastHandshake
}

// Manager owns the running tunnels, keyed by profile id. Tunnels
// start lazily on first dial and stay up until StopAll / Stop - an
// SSH reconnect through the same profile reuses the running device.
type Manager struct {
	mu      sync.Mutex
	tunnels map[string]*Tunnel
	// bindPhysical, when true, sources tunnel UDP from the physical NIC's
	// address (see bind.go) instead of the default all-interfaces bind, so the
	// handshake survives another VPN hijacking the default route. Applied to
	// tunnels started AFTER it is set (reconnect a profile to pick up a change).
	bindPhysical bool
	// OnSilence, when set, hears that a tunnel's peer was found dead.
	OnSilence func(profileID string)
}

func NewManager() *Manager {
	return &Manager{tunnels: make(map[string]*Tunnel)}
}

// SetBindPhysical toggles physical-NIC source binding for tunnels started from
// now on. Existing tunnels keep their current bind until restarted.
func (m *Manager) SetBindPhysical(on bool) {
	m.mu.Lock()
	m.bindPhysical = on
	m.mu.Unlock()
}

// Ensure returns the running tunnel for the profile, starting it if
// needed. The profile must arrive with secrets already resolved
// (PrivateKey and any PresharedKeys populated from the vault).
func (m *Manager) Ensure(p *Profile) (*Tunnel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tunnels[p.ID]; ok {
		return t, nil
	}
	t, err := startTunnel(p, m.bindPhysical)
	if err != nil {
		return nil, err
	}
	if tell := m.OnSilence; tell != nil {
		t.onSilence = func() { tell(p.ID) }
	}
	m.tunnels[p.ID] = t
	log.Printf("wg: tunnel up for profile %s (%s)", p.Name, p.ID)
	return t, nil
}

// Get returns a running tunnel or nil.
func (m *Manager) Get(profileID string) *Tunnel {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tunnels[profileID]
}

// RunningIDs returns the profile ids of every currently-running tunnel.
func (m *Manager) RunningIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.tunnels))
	for id := range m.tunnels {
		ids = append(ids, id)
	}
	return ids
}

// Stop tears down one tunnel. Existing net.Conns dialed through it
// die with it - callers own that lifecycle (same contract as killing
// an SSH session with forwards on it).
func (m *Manager) Stop(profileID string) {
	m.mu.Lock()
	t, ok := m.tunnels[profileID]
	if ok {
		delete(m.tunnels, profileID)
	}
	m.mu.Unlock()
	if ok {
		t.dev.Close()
		log.Printf("wg: tunnel %s stopped", t.Name)
	}
}

// StopAll tears down everything (app shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	ts := m.tunnels
	m.tunnels = make(map[string]*Tunnel)
	m.mu.Unlock()
	for _, t := range ts {
		t.dev.Close()
	}
}

// Status reports the tunnel state for one profile; Running=false
// with zero fields when it isn't up.
func (m *Manager) Status(profileID string) Status {
	m.mu.Lock()
	t := m.tunnels[profileID]
	m.mu.Unlock()
	if t == nil {
		return Status{ProfileID: profileID}
	}
	return t.status()
}

// silentPeer finds the peer a timed out dial waited for and tells whether it
// has not answered lately: the one that carries the addresses dialled, or the
// resolver's when the name was not resolved.
// quiet are the peers that did not answer a handshake during the dial: how
// lately they answered before says nothing then.
func (t *Tunnel) silentPeer(ips []netip.Addr, quiet map[string]Status) (string, Status, bool) {
	if len(ips) == 0 {
		ips = t.dns
	}
	var last Status
	peer := ""
	for _, ip := range ips {
		key, ok := t.routeFor(ip)
		if !ok {
			continue
		}
		st := t.statusOf(key)
		if was, asked := quiet[key]; (!asked || st.heardSince(was)) && st.LastHandshake >= time.Now().Add(-handshakeFresh).Unix() {
			return "", Status{}, false
		}
		last, peer = st, key
	}
	return peer, last, peer != ""
}

// routeFor is the peer whose allowed IPs carry ip. The longest prefix wins, and
// of two equal ones the later peer, as in the device.
func (t *Tunnel) routeFor(ip netip.Addr) (string, bool) {
	key, bits := "", -1
	for _, r := range t.routes {
		if r.net.Contains(ip.Unmap()) && r.net.Bits() >= bits {
			key, bits = r.peer, r.net.Bits()
		}
	}
	return key, bits >= 0
}

type peerRoute struct {
	net  netip.Prefix
	peer string // public key, hex
}

func (t *Tunnel) status() Status {
	st := t.statusOf("")
	st.Silent = t.isSilent()
	return st
}

// statusOf adds up the peers, or reads the one with the given key.
func (t *Tunnel) statusOf(peer string) Status {
	st := Status{ProfileID: t.ProfileID, Running: true, StartedAt: t.startedAt.Unix()}
	cur := ""
	dump, err := t.dev.IpcGet()
	if err != nil {
		return st
	}
	for _, line := range strings.Split(dump, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if k == "public_key" {
			cur = v
		}
		if peer != "" && cur != peer {
			continue
		}
		switch k {
		case "last_handshake_time_sec":
			if n, err := parseI64(v); err == nil && n > st.LastHandshake {
				st.LastHandshake = n
			}
		case "rx_bytes":
			if n, err := parseI64(v); err == nil {
				st.RxBytes += n
			}
		case "tx_bytes":
			if n, err := parseI64(v); err == nil {
				st.TxBytes += n
			}
		}
	}
	return st
}

func parseI64(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

// startTunnel builds the netstack TUN + wireguard device from the
// profile and brings it up.
func startTunnel(p *Profile, bindPhysical bool) (*Tunnel, error) {
	if p.PrivateKey == "" {
		return nil, fmt.Errorf("profile %s: private key not available (vault locked?)", p.Name)
	}
	addrs, err := p.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("interface address: %w", err)
	}
	dns, err := p.DNSAddrs()
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	mtu := p.MTU
	if mtu <= 0 {
		mtu = defaultMTU
	}
	tunDev, tnet, err := netstack.CreateNetTUN(addrs, dns, mtu)
	if err != nil {
		return nil, fmt.Errorf("netstack: %w", err)
	}

	uapi, err := buildUAPI(p)
	if err != nil {
		return nil, err
	}
	// Choose the UDP bind. Default: all-interfaces (stock behaviour). When
	// physical-NIC binding is enabled AND we can identify a physical NIC, source
	// from it so the handshake bypasses a hijacking default route (e.g. UniFi
	// Identity TUN Mode). If no physical NIC is found, fall back to the default
	// bind rather than failing the tunnel.
	var bind conn.Bind = conn.NewDefaultBind()
	if bindPhysical {
		if src, ok := pickPhysicalSource(); ok {
			bind = newSourceBind(src)
			log.Printf("wg[%s]: source-binding UDP to physical NIC %s", p.Name, src)
		} else {
			log.Printf("wg[%s]: physical-NIC bind requested but no physical NIC found; using default bind", p.Name)
		}
	}
	dev := device.NewDevice(tunDev, bind, device.NewLogger(device.LogLevelError, fmt.Sprintf("wg[%s] ", p.Name)))
	if err := dev.IpcSet(uapi); err != nil {
		dev.Close()
		return nil, fmt.Errorf("configure device: %w", err)
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, fmt.Errorf("device up: %w", err)
	}
	// WireGuard shakes hands only once there is something to send. Do it now,
	// so the status says whether the other side answers.
	var routes []peerRoute
	for _, peer := range p.Peers {
		if h, err := keyToHex(peer.PublicKey); err == nil {
			for _, c := range peer.AllowedIPs {
				if n, err := netip.ParsePrefix(normalizeCIDR(c)); err == nil {
					routes = append(routes, peerRoute{n.Masked(), h})
				}
			}
		}
		var pk device.NoisePublicKey
		if h, err := keyToHex(peer.PublicKey); err == nil && pk.FromHex(h) == nil {
			if dp := dev.LookupPeer(pk); dp != nil {
				_ = dp.SendHandshakeInitiation(false)
			}
		}
	}
	return &Tunnel{ProfileID: p.ID, Name: p.Name, dev: dev, tnet: tnet, dns: dns, routes: routes, search: p.Search, startedAt: time.Now()}, nil
}

// buildUAPI renders the device.IpcSet key=value block: hex keys,
// resolved endpoints. Endpoints get a DNS resolve HERE (over the
// normal network - the tunnel isn't up yet), matching what wg-quick
// does.
func buildUAPI(p *Profile) (string, error) {
	var b strings.Builder
	priv, err := keyToHex(p.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("private key: %w", err)
	}
	fmt.Fprintf(&b, "private_key=%s\n", priv)
	for i, peer := range p.Peers {
		pub, err := keyToHex(peer.PublicKey)
		if err != nil {
			return "", fmt.Errorf("peer %d public key: %w", i+1, err)
		}
		fmt.Fprintf(&b, "public_key=%s\n", pub)
		if peer.PresharedKey != "" {
			psk, err := keyToHex(peer.PresharedKey)
			if err != nil {
				return "", fmt.Errorf("peer %d preshared key: %w", i+1, err)
			}
			fmt.Fprintf(&b, "preshared_key=%s\n", psk)
		}
		ep, err := resolveEndpoint(peer.Endpoint)
		if err != nil {
			return "", fmt.Errorf("peer %d endpoint %q: %w", i+1, peer.Endpoint, err)
		}
		fmt.Fprintf(&b, "endpoint=%s\n", ep)
		if peer.Keepalive > 0 {
			fmt.Fprintf(&b, "persistent_keepalive_interval=%d\n", peer.Keepalive)
		}
		for _, cidr := range peer.AllowedIPs {
			fmt.Fprintf(&b, "allowed_ip=%s\n", normalizeCIDR(cidr))
		}
	}
	return b.String(), nil
}

// resolveEndpoint turns host:port into ip:port (UAPI refuses names).
// IPv4 is preferred when both families resolve - the common case for
// WG endpoints on dual-stack names.
func resolveEndpoint(ep string) (string, error) {
	host, port, err := net.SplitHostPort(ep)
	if err != nil {
		return "", err
	}
	if a, err := netip.ParseAddr(host); err == nil {
		pn, err := parsePort(port)
		if err != nil {
			return "", err
		}
		return netip.AddrPortFrom(a, pn).String(), nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return "", err
	}
	var pick net.IP
	for _, ip := range ips {
		if ip.To4() != nil {
			pick = ip
			break
		}
	}
	if pick == nil && len(ips) > 0 {
		pick = ips[0]
	}
	if pick == nil {
		return "", fmt.Errorf("no addresses")
	}
	a, ok := netip.AddrFromSlice(pick)
	if !ok {
		return "", fmt.Errorf("bad resolved address %v", pick)
	}
	pn, err := parsePort(port)
	if err != nil {
		return "", err
	}
	return netip.AddrPortFrom(a.Unmap(), pn).String(), nil
}

// parsePort is an endpoint port: 1-65535, never a silent 0 or a wrapped
// value (:70000 used to become 4464).
func parsePort(s string) (uint16, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("bad endpoint port %q", s)
	}
	return uint16(n), nil
}
