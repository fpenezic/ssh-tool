package main

// Local proxy: a network profile exposed as a SOCKS5 proxy on a fixed
// port, so something outside the app (a CI runner's gateway container,
// curl, a browser) can reach the profile's network. Every connection
// brings the tunnel up on demand and holds it while open; the idle stop
// applies after the last one. Always behind a username and password:
// the listener can be reached by other local processes and containers.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
	"ssh-tool/internal/wg"
)

// LocalProxyConfig is the profile's local proxy setting (config_json
// "local_proxy").
type LocalProxyConfig struct {
	// Enabled: the profile's own proxy on Port.
	Enabled bool `json:"enabled"`
	// Shared: the profile takes part in the shared proxy, which picks a
	// profile by destination (app_sharedproxy.go).
	Shared bool   `json:"shared,omitempty"`
	Bind   string `json:"bind,omitempty"` // listen address, default 127.0.0.1
	Port   int    `json:"port"`
	// Networks are extra destinations for the gateway's routes, beyond
	// what the profile knows (pushed routes, connections in the tree).
	Networks []string `json:"networks,omitempty"`
	// Domains are DNS suffixes the app proxy sends through this profile by
	// name, resolved inside the VPN (example.com takes db1.example.com),
	// beyond the ones the gateway reports. They are search domains too: a
	// short name the local resolver does not know is tried in them.
	Domains []string `json:"domains,omitempty"`
}

const localProxyUser = "ssh-tool"

func localProxyVaultKey(profileID string) string { return "local_proxy:" + profileID }

type localProxy struct {
	ln   net.Listener
	addr string
}

var localProxies = struct {
	sync.Mutex
	m map[string]*localProxy
}{m: map[string]*localProxy{}}

func profileLocalProxy(configJSON string) LocalProxyConfig {
	var v struct {
		LocalProxy LocalProxyConfig `json:"local_proxy"`
	}
	_ = json.Unmarshal([]byte(configJSON), &v)
	return v.LocalProxy
}

func (c *LocalProxyConfig) normalize() error {
	c.Bind = strings.TrimSpace(c.Bind)
	if c.Bind == "" {
		c.Bind = "127.0.0.1"
	}
	if c.Enabled {
		if _, err := netip.ParseAddr(c.Bind); err != nil {
			return fmt.Errorf("listen address %q is not an IP address", c.Bind)
		}
		if c.Port < 1 || c.Port > 65535 {
			return fmt.Errorf("port must be 1-65535")
		}
	}
	var nets []string
	for _, n := range c.Networks {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		p, err := parseRoute(n)
		if err != nil {
			return fmt.Errorf("network %q: %w", n, err)
		}
		nets = append(nets, p.String())
	}
	c.Networks = nets
	var doms []string
	seen := map[string]bool{}
	for _, d := range c.Domains {
		if strings.TrimSpace(d) == "" {
			continue
		}
		n, err := normalizeDomain(d)
		if err != nil {
			return fmt.Errorf("domain %q: %w", strings.TrimSpace(d), err)
		}
		if !seen[n] {
			seen[n] = true
			doms = append(doms, n)
		}
	}
	c.Domains = doms
	return nil
}

// normalizeDomain reads a DNS suffix as typed or as a gateway sends it:
// lower case, without a leading "*." or "." and a trailing ".". Labels are
// letters, digits, hyphens and underscores (split DNS lists carry
// _msdcs.example.com and the like).
func normalizeDomain(s string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(s))
	d = strings.TrimPrefix(d, "*.")
	d = strings.Trim(d, ".")
	if d == "" {
		return "", errors.New("empty")
	}
	if len(d) > 253 {
		return "", errors.New("longer than 253 characters")
	}
	labels := strings.Split(d, ".")
	// A last label of digits alone is no top-level domain: it would make
	// addresses ("192.0.2.1") look like names in the domain.
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", errors.New("not a domain name (it ends in a number)")
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 {
			return "", errors.New("not a domain name")
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return "", errors.New("not a domain name")
			}
		}
	}
	return d, nil
}

// domainOf is the suffix of host that one of domains is, longest first
// ("" when none): db1.prod.example.com is in prod.example.com before
// example.com. A host equal to a domain is in it too.
func domainOf(host string, domains []string) string {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	best := ""
	for _, d := range domains {
		if (h == d || strings.HasSuffix(h, "."+d)) && len(d) > len(best) {
			best = d
		}
	}
	return best
}

// profileDomains is what the app proxy routes by name through a profile:
// the domains the gateway reported last (search and split DNS) and the
// ones added by hand, with where they came from; search is the list a
// short name is tried in (the gateway's search domains, then the hand
// ones).
func profileDomains(row *store.NetworkProfile, cfg LocalProxyConfig) (domains []string, gateway map[string]bool, search []string) {
	var v struct {
		Domains []string `json:"last_domains"`
		Search  []string `json:"last_search_domains"`
	}
	_ = json.Unmarshal([]byte(row.ConfigJSON), &v)
	// A WireGuard profile's search domains, from the DNS line of its
	// config, count as added by hand (the user wrote them), after the
	// gateway's and with the Extra DNS domains.
	wgSearch, _ := wgConfigSearch(row.ConfigJSON)
	gateway = map[string]bool{}
	seen := map[string]bool{}
	add := func(list *[]string, d string) {
		if n, err := normalizeDomain(d); err == nil && !seen[n] {
			seen[n] = true
			*list = append(*list, n)
		}
	}
	for _, d := range v.Domains {
		add(&domains, d)
	}
	for _, d := range domains {
		gateway[d] = true
	}
	hand := append(append([]string(nil), wgSearch...), cfg.Domains...)
	for _, d := range hand {
		add(&domains, d)
		// Added by hand too: the user's word, which beats a gateway's
		// (sharedByDomain).
		if n, err := normalizeDomain(d); err == nil {
			delete(gateway, n)
		}
	}
	seen = map[string]bool{}
	for _, d := range v.Search {
		add(&search, d)
	}
	for _, d := range wgSearch {
		add(&search, d)
	}
	for _, d := range cfg.Domains {
		add(&search, d)
	}
	return domains, gateway, search
}

// wgConfigSearch is a WireGuard profile's search domains (the names on its
// config's DNS line). Without a DNS server on that line nothing resolves
// a name in them inside the tunnel, so they are not used: ignored is
// true then, for the Proxy tab to say so.
func wgConfigSearch(configJSON string) (search []string, ignored bool) {
	var v struct {
		DNS    []string `json:"dns"`
		Search []string `json:"search_domains"`
	}
	if json.Unmarshal([]byte(configJSON), &v) != nil || len(v.Search) == 0 {
		return nil, false
	}
	if len(v.DNS) == 0 {
		return nil, true
	}
	return v.Search, false
}

// parseRoute reads a CIDR or a bare address (a host route).
func parseRoute(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(strings.SplitN(s, " ", 2)[0])
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, errors.New("not an address or CIDR")
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// NetworkProfileSetLocalProxy turns a profile's local proxy on or off and
// (re)starts its listener. The password is generated once and kept in
// the vault.
func (a *App) NetworkProfileSetLocalProxy(id string, cfg LocalProxyConfig) (*NetworkProfileInfo, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if cfg.Enabled {
		if _, err := a.localProxyPassword(id); err != nil {
			return nil, err
		}
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(row.ConfigJSON), &m); err != nil {
		return nil, fmt.Errorf("bad config: %w", err)
	}
	m["local_proxy"], _ = json.Marshal(cfg)
	out, _ := json.Marshal(m)
	// The old listener has to go before the new one can take its port.
	// When the new one cannot start (the port is taken) or the save fails,
	// the old one comes back: the stored config still says enabled, and
	// nothing would listen until the app restarts.
	restoreOld := func() {
		stopLocalProxy(id)
		if old := profileLocalProxy(row.ConfigJSON); old.Enabled && old.normalize() == nil {
			if err := a.startLocalProxy(id, old); err != nil {
				log.Printf("network: local proxy for %q: the previous listener did not come back: %v", row.Name, err)
			}
		}
	}
	stopLocalProxy(id)
	if cfg.Enabled {
		if err := a.startLocalProxy(id, cfg); err != nil {
			restoreOld()
			return nil, err
		}
	}
	updated, err := a.db.UpdateNetworkProfile(id, row.Name, string(out))
	if err != nil {
		restoreOld()
		return nil, err
	}
	a.recordAudit("network.profile.local_proxy", id, map[string]string{
		"enabled": strconv.FormatBool(cfg.Enabled), "shared": strconv.FormatBool(cfg.Shared),
		"listen": net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port)),
	})
	sharedRoutesInvalidate()
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// localProxyPassword returns the profile's proxy password, creating it on
// first use.
func (a *App) localProxyPassword(id string) (string, error) {
	return a.proxyPasswordAt(localProxyVaultKey(id))
}

// proxyPasswordAt returns the proxy password under a vault key, creating
// it on first use.
func (a *App) proxyPasswordAt(key string) (string, error) {
	if pw, ok, err := a.vault.Get(key); err != nil {
		return "", fmt.Errorf("local proxy password: %w", err)
	} else if ok && pw != "" {
		return pw, nil
	}
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	pw := base64.RawURLEncoding.EncodeToString(b)
	if err := a.vault.Put(key, pw); err != nil {
		return "", fmt.Errorf("local proxy password: %w", err)
	}
	return pw, nil
}

// startLocalProxies brings up every enabled local proxy (app start).
func (a *App) startLocalProxies() {
	if c := a.sharedProxyConfig(); c.Enabled {
		if err := a.startSharedProxy(c); err != nil {
			log.Printf("network: shared proxy: %v", err)
		}
	}
	rows, err := a.db.ListNetworkProfiles()
	if err != nil {
		return
	}
	for _, r := range rows {
		if cfg := profileLocalProxy(r.ConfigJSON); cfg.Enabled {
			// Stored configs are normalised on save, but one written
			// elsewhere (an import, a hand edit) may lack the address:
			// an empty one would listen on every interface.
			if err := cfg.normalize(); err != nil {
				log.Printf("network: local proxy for %q: %v", r.Name, err)
				continue
			}
			if err := a.startLocalProxy(r.ID, cfg); err != nil {
				log.Printf("network: local proxy for %q: %v", r.Name, err)
			}
		}
	}
}

// listenErr words a failed listen: a port already taken is the usual
// case (the app proxy, another profile's proxy, another program), and the
// raw socket error does not say so on Windows ("Only one usage of each
// socket address ...").
func listenErr(addr string, port int, err error) error {
	msg := err.Error()
	if errors.Is(err, syscall.EADDRINUSE) || strings.Contains(msg, "address already in use") || strings.Contains(msg, "Only one usage of each socket address") {
		return fmt.Errorf("port %d is already in use on %s (the app proxy, another profile's proxy or another program): pick another port", port, addr)
	}
	return fmt.Errorf("listen on %s: %w", addr, err)
}

func (a *App) startLocalProxy(id string, cfg LocalProxyConfig) error {
	addr := net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return listenErr(addr, cfg.Port, err)
	}
	localProxies.Lock()
	// An entry this replaces (two updates of one profile racing) is
	// closed, or its listener would be orphaned: stopLocalProxy only
	// closes the one in the map.
	if old := localProxies.m[id]; old != nil {
		_ = old.ln.Close()
	}
	localProxies.m[id] = &localProxy{ln: ln, addr: addr}
	localProxies.Unlock()
	log.Printf("network: local proxy for profile %s listening on %s", id, addr)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go a.serveLocalProxy(id, c)
		}
	}()
	return nil
}

func stopLocalProxy(id string) {
	localProxies.Lock()
	p := localProxies.m[id]
	delete(localProxies.m, id)
	localProxies.Unlock()
	if p != nil {
		_ = p.ln.Close()
	}
}

func stopLocalProxies() {
	stopSharedProxy()
	localProxies.Lock()
	ids := make([]string, 0, len(localProxies.m))
	for id := range localProxies.m {
		ids = append(ids, id)
	}
	localProxies.Unlock()
	for _, id := range ids {
		stopLocalProxy(id)
	}
}

// serveLocalProxy is one client of a profile's own proxy.
func (a *App) serveLocalProxy(id string, c net.Conn) {
	a.serveSOCKS(c, func(pw string) bool {
		want, err := a.localProxyPassword(id)
		if err != nil {
			// Usually a locked vault: say so, or the refusal below reads
			// as a client with the wrong password.
			log.Printf("network: local proxy (profile %s): cannot check the password: %v", id, err)
			return false
		}
		return subtleEqual(pw, want)
	}, func(host string) (string, []string, error) { return id, []string{host}, nil }, "profile "+id)
}

// serveSOCKS is one SOCKS5 client: username/password auth (RFC 1929),
// or none when checkPass is nil (the browser proxy: browsers cannot send
// SOCKS credentials), then CONNECT through the tunnel of the profile
// pick chooses for the destination host; pick returning "" dials
// directly.
// pick returns the profile (or jump route) for a destination and the hosts
// to dial for it, tried in order until one answers; see sharedPick for why
// they can differ from the asked one.
func (a *App) serveSOCKS(c net.Conn, checkPass func(string) bool, pick func(host string) (id string, dialHosts []string, err error), what string) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	want := byte(2)
	if checkPass == nil {
		want = 0
	}
	offered := false
	for _, m := range methods {
		if m == want {
			offered = true
		}
	}
	if !offered {
		_, _ = c.Write([]byte{5, 0xff})
		return
	}
	_, _ = c.Write([]byte{5, want})
	if checkPass != nil {
		user, pass, ok := readSOCKSAuth(c)
		if !ok {
			return
		}
		if user != localProxyUser || !checkPass(pass) {
			_, _ = c.Write([]byte{1, 1})
			log.Printf("network: local proxy (%s): refused a client with wrong credentials", what)
			return
		}
		_, _ = c.Write([]byte{1, 0})
	}
	// request: VER CMD RSV ATYP DST.ADDR DST.PORT
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil {
		return
	}
	reply := func(code byte) { _, _ = c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	if req[1] != 1 { // CONNECT only
		reply(7)
		return
	}
	var host string
	switch req[3] {
	case 1, 4:
		n := 4
		if req[3] == 4 {
			n = 16
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		ip, _ := netip.AddrFromSlice(b)
		host = ip.String()
	case 3:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	default:
		reply(8)
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	port := strconv.Itoa(int(binary.BigEndian.Uint16(pb)))
	target := net.JoinHostPort(host, port)

	id, dialHosts, err := pick(host)
	if err == nil && len(dialHosts) == 0 {
		err = errors.New("nothing to dial")
	}
	if err != nil {
		log.Printf("network: local proxy (%s): %s: %v", what, target, err)
		reply(2) // not allowed by ruleset
		return
	}
	// Dial what the decision was made on, not a name the far side might
	// resolve elsewhere.
	target = net.JoinHostPort(dialHosts[0], port)
	var d tunnelDialer = &net.Dialer{}
	name := "direct"
	if conn := jumpConnOf(id); conn != "" {
		// A tree connection with a jump host: opened from its last hop,
		// the way its terminal connects (VPN, chain, prompts included).
		_ = c.SetDeadline(time.Now().Add(6 * time.Minute))
		ctx, cancel := context.WithTimeout(withBackgroundStart(context.Background()), 5*time.Minute)
		up, release, err := a.jumpDial(ctx, conn, target)
		cancel()
		if err != nil {
			log.Printf("network: local proxy (%s): jump host of %s: dial %s: %v", what, conn, target, err)
			reply(5)
			return
		}
		defer release()
		a.relaySOCKS(c, up, reply)
		return
	}
	if id != "" {
		row, err := a.db.GetNetworkProfile(id)
		if err != nil || row == nil {
			reply(1)
			return
		}
		name = row.Name
		// A login prompt (one-time code) can take a while; the client waits.
		// A login the last proxy client started that did not finish is
		// not started again (app_loginhold.go).
		_ = c.SetDeadline(time.Now().Add(6 * time.Minute))
		if d, err = a.ensureTunnelInBackground(context.Background(), row); err != nil {
			if !errors.Is(err, errLoginHeld) { // logged once a minute
				log.Printf("network: local proxy %q: tunnel: %v", row.Name, err)
			}
			reply(1)
			return
		}
		hold := fmt.Sprintf("proxy:%s:%d", id, time.Now().UnixNano())
		a.wgAcquire(id, hold)
		defer a.wgRelease(hold)
	}
	// Each address in turn, inside one overall bound: the next one when an
	// address does not answer. Every attempt gets its share of the time
	// left, so a silent first address cannot use it all up.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	var up net.Conn
	for i, h := range dialHosts {
		target = net.JoinHostPort(h, port)
		dl, _ := ctx.Deadline()
		actx, acancel := context.WithTimeout(ctx, time.Until(dl)/time.Duration(len(dialHosts)-i))
		up, err = d.DialContext(actx, "tcp", target)
		acancel()
		if err == nil || ctx.Err() != nil {
			break
		}
		log.Printf("network: local proxy %q: dial %s: %v", name, target, err)
	}
	cancel()
	if err != nil {
		log.Printf("network: local proxy %q: dial %s: %v", name, target, err)
		reply(5)
		return
	}
	a.relaySOCKS(c, up, reply)
}

// relaySOCKS answers the client's CONNECT and copies both ways until the
// connection ends; it closes up.
func (a *App) relaySOCKS(c, up net.Conn, reply func(byte)) {
	defer up.Close()
	reply(0)
	_ = c.SetDeadline(time.Time{})
	// Each copy reports whether it could pass the EOF on (half-close);
	// last is when either direction last moved bytes.
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	done := make(chan bool, 2)
	pass := func(to, from net.Conn) {
		src := &endReader{r: activityReader{from, &last}}
		_, err := io.Copy(to, src)
		// The client is gone, or was closed here with the port: nobody is left
		// to finish for. When it is the far end that takes no more, what it
		// said last still goes to the client.
		if clientGone := from == c && src.failed || to == c && err != nil && !src.failed; clientGone {
			_ = c.Close()
			_ = up.Close()
		}
		// After an error nobody promised to finish: the idle limit below ends
		// the rest, or an idle client would hold the profile for good.
		done <- closeWrite(to) && !src.failed
	}
	go pass(up, c)
	go pass(c, up)
	if <-done {
		<-done // the far side saw EOF and finishes in its own time
		return
	}
	// A tunnel conn may have no half-close (the SOCKS wrapper of a plugin
	// tunnel hides it), so the other side never sees EOF and its copy
	// (with the profile hold) would last until the far end gives up. Both
	// ends close once the remaining direction has been idle for 30 s; a
	// response still streaming keeps it alive.
	idle := relayIdle
	tick := time.NewTicker(idle / 6)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			if time.Since(time.Unix(0, last.Load())) > idle {
				_ = c.Close()
				_ = up.Close()
				<-done
				return
			}
		}
	}
}

// relayIdle ends a relay with one side finished; a test shortens it.
var relayIdle = 30 * time.Second

// endReader notes whether its source ended with an error, not an EOF.
type endReader struct {
	r      io.Reader
	failed bool
}

func (e *endReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	e.failed = err != nil && err != io.EOF
	return n, err
}

// activityReader stamps last on every read that moved bytes.
type activityReader struct {
	r    io.Reader
	last *atomic.Int64
}

func (a activityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 {
		a.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// readSOCKSAuth reads the RFC 1929 username / password request.
func readSOCKSAuth(c net.Conn) (user, pass string, ok bool) {
	h := make([]byte, 2)
	if _, err := io.ReadFull(c, h); err != nil || h[0] != 1 {
		return "", "", false
	}
	u := make([]byte, h[1])
	if _, err := io.ReadFull(c, u); err != nil {
		return "", "", false
	}
	pl := make([]byte, 1)
	if _, err := io.ReadFull(c, pl); err != nil {
		return "", "", false
	}
	p := make([]byte, pl[0])
	if _, err := io.ReadFull(c, p); err != nil {
		return "", "", false
	}
	return string(u), string(p), true
}

// closeWrite half-closes c; false when it cannot (no half-close, or it
// failed).
func closeWrite(c net.Conn) bool {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite() == nil
	}
	return false
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// LocalProxyDetails is what the UI shows / copies for a profile's proxy.
type LocalProxyDetails struct {
	URL     string   `json:"url"`     // socks5://user:pass@host:port, for the host
	Routes  []string `json:"routes"`  // destinations to send to the proxy
	Sources []string `json:"sources"` // where they came from, for the hint
	// Domains the app proxy sends through by name; GatewayDomains are the
	// ones of them the gateway reported (the rest were added by hand).
	Domains        []string `json:"domains"`
	GatewayDomains []string `json:"gateway_domains"`
	// ConfigDomains are the ones from a WireGuard config's DNS line;
	// ConfigDomainsIgnored is set when that line names domains but no
	// DNS server, so they are left out.
	ConfigDomains        []string `json:"config_domains"`
	ConfigDomainsIgnored bool     `json:"config_domains_ignored"`
	Gateway              string   `json:"gateway"` // docker run for a tun2socks gateway
	Listening            bool     `json:"listening"`
}

// NetworkProfileLocalProxyDetails builds the proxy URL, the routes the
// profile reaches and a ready gateway command. With the profile's own
// proxy off it carries the routes only.
func (a *App) NetworkProfileLocalProxyDetails(id string) (*LocalProxyDetails, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	cfg := profileLocalProxy(row.ConfigJSON)
	routes, sources := a.profileRoutes(row, cfg)
	d := &LocalProxyDetails{Routes: collapseRoutes(routes), Sources: sources, Domains: []string{}, GatewayDomains: []string{}, ConfigDomains: []string{}}
	if s, ignored := wgConfigSearch(row.ConfigJSON); ignored {
		d.ConfigDomainsIgnored = true
	} else {
		for _, dm := range s {
			if n, err := normalizeDomain(dm); err == nil {
				d.ConfigDomains = append(d.ConfigDomains, n)
			}
		}
	}
	doms, gw, _ := profileDomains(row, cfg)
	for _, dm := range doms {
		d.Domains = append(d.Domains, dm)
		if gw[dm] {
			d.GatewayDomains = append(d.GatewayDomains, dm)
		}
	}
	if !cfg.Enabled {
		// Routes only: what the app proxy sends through this profile.
		return d, nil
	}
	pw, err := a.localProxyPassword(id)
	if err != nil {
		return nil, err
	}
	d.URL = fmt.Sprintf("socks5://%s:%s@%s", localProxyUser, pw, net.JoinHostPort(displayHost(cfg.Bind), strconv.Itoa(cfg.Port)))
	localProxies.Lock()
	d.Listening = localProxies.m[id] != nil
	localProxies.Unlock()
	d.Gateway = gatewayCommand("sshtool-gw-"+slugName(row.Name), pw, cfg.Port, d.Routes)
	return d, nil
}

// gatewayCommand is the docker run for a tun2socks gateway sending routes
// into the proxy, on one line so it pastes into PowerShell as well as a
// POSIX shell. From a container the host is host.docker.internal
// (Docker Desktop forwards it to the host's loopback; on Linux,
// host-gateway). tun2socks sends everything to the proxy by default:
// EXTRA_COMMANDS drops its catch-all rule so only the routes go there
// (gotcha 108).
func gatewayCommand(name, pw string, port int, routes []string) string {
	return strings.Join([]string{
		"docker run -d --name " + name + " --restart unless-stopped",
		"--cap-add NET_ADMIN --device /dev/net/tun",
		"--add-host host.docker.internal:host-gateway",
		fmt.Sprintf("-e PROXY=socks5://%s:%s@host.docker.internal:%d", localProxyUser, pw, port),
		"-e TUN_INCLUDED_ROUTES=" + strings.Join(routes, ","),
		"-e EXTRA_COMMANDS='ip rule del not fwmark 0x22b table 0x22b'",
		tun2socksImage,
	}, " ")
}

// displayHost is where a client on this machine reaches a listener: a
// wildcard bind is reached on loopback.
func displayHost(bind string) string {
	switch bind {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	}
	return bind
}

// collapseRoutes drops routes another route in the list already covers
// (a connection's /32 inside a pushed /16), sorted.
func collapseRoutes(routes []string) []string {
	var ps []netip.Prefix
	for _, r := range routes {
		if p, err := netip.ParsePrefix(r); err == nil {
			ps = append(ps, p.Masked())
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].Bits() < ps[j].Bits() })
	var keep []netip.Prefix
next:
	for _, p := range ps {
		for _, k := range keep {
			if k.Bits() <= p.Bits() && k.Contains(p.Addr()) {
				continue next
			}
		}
		keep = append(keep, p)
	}
	out := make([]string, 0, len(keep))
	for _, k := range keep {
		out = append(out, k.String())
	}
	sort.Strings(out)
	return out
}

// tun2socksImage is the gateway image the generated command uses.
const tun2socksImage = "xjasonlyu/tun2socks:v2.6.0"

func slugName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// profileRoutes is what a profile reaches: its routes (WireGuard
// AllowedIPs, or what an OpenConnect / OpenVPN server pushed last time),
// the IP addresses of connections that use it, and the extra networks
// on the proxy. Default routes are left out: a full-tunnel server would
// otherwise pull every destination into the customer's VPN.
func (a *App) profileRoutes(row *store.NetworkProfile, cfg LocalProxyConfig) ([]string, []string) {
	set := map[netip.Prefix]bool{}
	var sources []string
	add := func(s string) bool {
		p, err := parseRoute(s)
		if err != nil || p.Bits() == 0 {
			return false
		}
		set[p] = true
		return true
	}
	n := 0
	switch parsePolicy(row.ConfigJSON).Kind {
	case kindWireguard:
		var p wg.Profile
		_ = json.Unmarshal([]byte(row.ConfigJSON), &p)
		for _, peer := range p.Peers {
			for _, r := range peer.AllowedIPs {
				if add(r) {
					n++
				}
			}
		}
		if n > 0 {
			sources = append(sources, fmt.Sprintf("%d from the WireGuard peers", n))
		}
	default:
		var v struct {
			LastRoutes []string `json:"last_routes"`
		}
		_ = json.Unmarshal([]byte(row.ConfigJSON), &v)
		for _, r := range v.LastRoutes {
			if add(r) {
				n++
			}
		}
		if n > 0 {
			sources = append(sources, fmt.Sprintf("%d pushed by the server (last connect)", n))
		} else {
			sources = append(sources, "none pushed yet - connect once, or the server sends a full tunnel only")
		}
	}
	n = 0
	if conns, err := a.db.ListConnections(nil); err == nil {
		folders, _ := a.db.ListFolders()
		for _, c := range conns {
			rs := resolver.ResolveWith(c, folders)
			if rs.NetworkProfileID == nil || *rs.NetworkProfileID != row.ID {
				continue
			}
			if ip, err := netip.ParseAddr(rs.Hostname); err == nil && add(ip.String()) {
				n++
			}
		}
	}
	if n > 0 {
		sources = append(sources, fmt.Sprintf("%d connection address(es) using this profile", n))
	}
	n = 0
	for _, r := range cfg.Networks {
		if add(r) {
			n++
		}
	}
	if n > 0 {
		sources = append(sources, fmt.Sprintf("%d added by hand", n))
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p.String())
	}
	sort.Strings(out)
	return out, sources
}

// rememberGateway stores what a helper reported about its tunnel
// (OpenConnect / OpenVPN / Check Point): the routes, and the DNS domains
// (search domains, plus OpenConnect's split DNS), so the app proxy can
// route by them while the tunnel is down. A report with routes describes
// the whole tunnel: domains missing from it (the helpers leave empty
// lists out) clear the remembered ones, so a gateway that stopped
// pushing a domain no longer draws its names. A report without routes
// is partial and changes only what it carries.
func (a *App) rememberGateway(id string, info json.RawMessage) {
	var v struct {
		Routes   *[]string `json:"routes"`
		Search   []string  `json:"search_domains"`
		SplitDNS []string  `json:"split_dns"`
	}
	if json.Unmarshal(info, &v) != nil {
		return
	}
	var sent []string
	if v.Routes != nil {
		sent = *v.Routes
	}
	var routes []string
	for _, r := range sent {
		if p, err := parseRoute(r); err == nil && p.Bits() > 0 {
			routes = append(routes, p.String())
		}
	}
	norm := func(in ...[]string) []string {
		var out []string
		seen := map[string]bool{}
		for _, l := range in {
			for _, d := range l {
				if n, err := normalizeDomain(d); err == nil && !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
		}
		return out
	}
	search := norm(v.Search)
	domains := norm(v.Search, v.SplitDNS)
	// A report that carries a routes field describes the whole tunnel,
	// an empty list included (NetBird with its last route removed sends
	// []); so does a full-tunnel VPN's default route alone, which is kept
	// out of the stored routes. Without the field the report is partial.
	complete := v.Routes != nil
	if !complete && len(domains) == 0 {
		return
	}
	row, err := a.db.GetNetworkProfile(id)
	if err != nil || row == nil {
		return
	}
	m := map[string]json.RawMessage{}
	if json.Unmarshal([]byte(row.ConfigJSON), &m) != nil {
		return
	}
	changed := false
	set := func(key string, val []string) {
		if len(val) == 0 {
			if complete && m[key] != nil {
				delete(m, key)
				changed = true
			}
			return
		}
		nb, _ := json.Marshal(val)
		if string(m[key]) != string(nb) {
			m[key] = nb
			changed = true
		}
	}
	set("last_routes", routes)
	set("last_domains", domains)
	set("last_search_domains", search)
	if !changed {
		return
	}
	out, _ := json.Marshal(m)
	_, _ = a.db.UpdateNetworkProfile(id, row.Name, string(out))
	sharedRoutesInvalidate()
}
