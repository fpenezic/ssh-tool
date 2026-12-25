package main

// A browser through a network profile: an isolated browser (its own
// persistent profile per VPN, apart from the everyday one) behind a
// loopback SOCKS proxy that sends the profile's networks into the tunnel
// and everything else out directly, so the customer's intranet opens
// while the internet stays on the normal network. Browsers cannot send
// SOCKS credentials, so this proxy has none - like the SSH dynamic
// forwards - and listens on 127.0.0.1 only. It closes with the browser, with
// the VPN (Disconnect, Pause) and after an idle spell, and is listed under
// Tunnels while it is open.
// Web bookmarks in the tree (protocol "web") open through it.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

const browserProxyIdle = 30 * time.Minute

// browserHandover is longer than a browser runs that only hands its page to
// one that is open already.
const browserHandover = 10 * time.Second

type browserProxy struct {
	ln       net.Listener
	port     int
	mu       sync.Mutex
	active   int
	lastUsed time.Time
	conns    map[net.Conn]bool
	closed   bool
}

// browserStarted and browserEnded count the browser processes of a profile that
// run. The last one takes the port with it, if closePort.
func browserStarted(id string) {
	browserProxies.Lock()
	defer browserProxies.Unlock()
	browserProxies.windows[id]++
}

func browserEnded(id string, closePort bool) {
	browserProxies.Lock()
	browserProxies.windows[id]--
	var p *browserProxy
	if browserProxies.windows[id] == 0 && closePort {
		p = browserProxies.m[id]
		delete(browserProxies.m, id)
	}
	browserProxies.Unlock()
	if p != nil {
		p.close()
		EventsEmit("tunnels_changed", id)
	}
}

// add keeps an accepted connection, to end it with the port.
func (p *browserProxy) add(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	if p.conns == nil {
		p.conns = map[net.Conn]bool{}
	}
	p.conns[c] = true
	p.active, p.lastUsed = len(p.conns), time.Now()
	return true
}

func (p *browserProxy) done(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.conns, c)
	p.active, p.lastUsed = len(p.conns), time.Now()
}

func (p *browserProxy) close() {
	_ = p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.conns {
		_ = c.Close()
	}
}

// browserProxies is one listener per profile, on a port kept for the
// app's lifetime: a Chromium instance already running for the profile
// keeps the --proxy-server it was started with, so a reopened listener
// must come back on the same port.
var browserProxies = struct {
	sync.Mutex
	m     map[string]*browserProxy
	ports map[string]int
	// windows: how many browsers of the profile run or are being started;
	// running: those that did start.
	windows, running map[string]int
}{m: map[string]*browserProxy{}, ports: map[string]int{}, windows: map[string]int{}, running: map[string]int{}}

// browserRuns counts a browser that started or, with -1, ended.
func browserRuns(id string, n int) {
	browserProxies.Lock()
	defer browserProxies.Unlock()
	browserProxies.running[id] += n
}

// NetworkProfileOpenBrowser opens url ("" = a blank page) in the
// profile's isolated browser.
func (a *App) NetworkProfileOpenBrowser(id, url string) (*BrowserLaunchResult, error) {
	asked := time.Now()
	row, err := a.db.GetNetworkProfile(id)
	if err != nil || row == nil {
		return nil, fmt.Errorf("network profile %s not found", id)
	}
	url = strings.TrimSpace(url)
	if url != "" && !strings.Contains(url, "://") {
		url = "http://" + url
	}
	// The URL becomes a browser argument: only http(s), never something a
	// browser would read as a switch.
	if url != "" && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return nil, fmt.Errorf("only http and https addresses can be opened")
	}
	browserStarted(id) // first: another one ending now leaves the port open
	port, opened, err := a.ensureBrowserProxy(row)
	if err != nil {
		browserEnded(id, false)
		return nil, err
	}
	preferred, _, _ := a.db.GetSetting("preferred_browser_path")
	pid, err := sshlayer.LaunchIsolatedBrowser("127.0.0.1", uint16(port), url, sshlayer.LaunchOptions{
		PreferredPath:  preferred,
		Persistent:     true, // logins to the customer's tools survive
		ProfileBaseDir: store.DataDir(),
		ProfileKey:     "vpn-" + id,
		OnExit: func(ran time.Duration) {
			browserRuns(id, -1)
			// The last one: it may have been started on a port that was
			// closed and opened again since.
			browserEnded(id, ran > browserHandover)
		},
	})
	if err != nil {
		browserEnded(id, opened) // one opened for this browser only
		return nil, err
	}
	browserRuns(id, 1)
	liftStopped(id, asked) // the user opened it; its pages dial on their own
	a.recordAudit("network.profile.browser", id, map[string]string{"name": row.Name})
	return &BrowserLaunchResult{PID: pid}, nil
}

func (a *App) ensureBrowserProxy(row *store.NetworkProfile) (port int, opened bool, err error) {
	browserProxies.Lock()
	defer browserProxies.Unlock()
	if p := browserProxies.m[row.ID]; p != nil {
		p.mu.Lock()
		p.lastUsed = time.Now()
		p.mu.Unlock()
		return p.port, false, nil
	}
	addr := "127.0.0.1:" + strconv.Itoa(browserProxies.ports[row.ID])
	ln, err := net.Listen("tcp", addr)
	if err != nil && browserProxies.ports[row.ID] != 0 {
		// A window still open would keep sending its pages to the old port,
		// to whoever has it now.
		if browserProxies.running[row.ID] > 0 {
			return 0, false, fmt.Errorf("another program took port %d, which the open browser of %s still uses: close its windows and try again", browserProxies.ports[row.ID], row.Name)
		}
		ln, err = net.Listen("tcp", "127.0.0.1:0") // the old port got taken
	}
	if err != nil {
		return 0, false, fmt.Errorf("browser proxy: %w", err)
	}
	port = ln.Addr().(*net.TCPAddr).Port
	p := &browserProxy{ln: ln, port: port, lastUsed: time.Now()}
	browserProxies.m[row.ID] = p
	browserProxies.ports[row.ID] = port
	id := row.ID
	EventsEmit("tunnels_changed", id)
	log.Printf("network: browser proxy for %q on 127.0.0.1:%d", row.Name, port)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !p.add(c) {
				_ = c.Close()
				continue
			}
			go func() {
				defer p.done(c)
				a.serveSOCKS(c, nil, func(host string) (string, []string, error) {
					return a.browserPickAll(id, host)
				}, "browser")
			}()
		}
	}()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for range t.C {
			p.mu.Lock()
			idle := p.active == 0 && time.Since(p.lastUsed) > browserProxyIdle
			closed := p.closed
			p.mu.Unlock()
			if closed {
				return
			}
			if !idle {
				continue
			}
			if closeBrowserProxyIf(id, p) {
				log.Printf("network: browser proxy for profile %s idle, closed", id)
			}
			return
		}
	}()
	return port, true, nil
}

// closeBrowserProxy stops listening for a profile's browser. The next Browser on
// it opens the same port again, for a window that is still there.
func closeBrowserProxy(id string) { closeBrowserProxyIf(id, nil) }

// closeBrowserProxyIf closes it only while it is still only, unless that is nil.
func closeBrowserProxyIf(id string, only *browserProxy) bool {
	browserProxies.Lock()
	p := browserProxies.m[id]
	if p == nil || only != nil && p != only {
		browserProxies.Unlock()
		return false
	}
	delete(browserProxies.m, id)
	browserProxies.Unlock()
	p.close()
	EventsEmit("tunnels_changed", id)
	return true
}

// BrowserProxy is the open port of a profile's browser, for the Tunnels list.
type BrowserProxy struct {
	ProfileID string `json:"profile_id"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Active    int    `json:"active"` // connections through it now
}

func (a *App) BrowserProxiesList() []BrowserProxy {
	browserProxies.Lock()
	defer browserProxies.Unlock()
	out := []BrowserProxy{}
	for id, p := range browserProxies.m {
		p.mu.Lock()
		out = append(out, BrowserProxy{ProfileID: id, Name: a.networkProfileName(&id), Port: p.port, Active: p.active})
		p.mu.Unlock()
	}
	slices.SortFunc(out, func(x, y BrowserProxy) int { return strings.Compare(x.Name, y.Name) })
	return out
}

func (a *App) BrowserProxyClose(profileID string) { closeBrowserProxy(profileID) }

func stopBrowserProxies() {
	browserProxies.Lock()
	defer browserProxies.Unlock()
	for id, p := range browserProxies.m {
		p.close()
		delete(browserProxies.m, id)
	}
}

// browserPick sends a destination into the profile's tunnel when it is
// one of the profile's networks, a connection's name, or a name only the
// customer's DNS knows; anything else goes out directly (""). dialHost is
// what to dial: a name the local resolver (a hosts entry, say) put inside
// the profile's networks is dialed by that address, since the customer's
// DNS may not know it; the browser still sends the name (Host, SNI).
func (a *App) browserPick(id, host string) (pid, dialHost string, err error) {
	pid, hosts, err := a.browserPickAll(id, host)
	if len(hosts) > 0 {
		dialHost = hosts[0]
	}
	return pid, dialHost, err
}

// browserLookup is the local resolver browserPickAll asks (a test swaps it).
var browserLookup = net.DefaultResolver.LookupNetIP

// browserPickAll is browserPick with every address worth trying: a name
// the local resolver puts inside the profile's networks at several
// addresses gets all of them, in the resolver's order, so a dead one does
// not fail the page.
func (a *App) browserPickAll(id, host string) (pid string, dialHosts []string, err error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil || row == nil {
		return "", nil, errors.New("profile gone")
	}
	routes, _ := a.profileRoutes(row, profileLocalProxy(row.ConfigJSON))
	in := func(ip netip.Addr) bool {
		for _, r := range routes {
			if p, err := netip.ParsePrefix(r); err == nil && p.Contains(ip) {
				return true
			}
		}
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if in(ip.Unmap()) {
			return id, []string{host}, nil
		}
		return "", []string{host}, nil
	}
	// A connection's name goes into the tunnel whatever it resolves to
	// here; when the local resolver puts it inside the profile's networks
	// (a hosts entry for a name the customer's DNS does not know), that
	// address is what gets dialed, the same as for any other name.
	conn := a.profileHostname(id, host)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	addrs, err := browserLookup(ctx, "ip", host)
	cancel()
	if err != nil || len(addrs) == 0 {
		// Unknown here: most likely an intranet name, resolved inside
		// the VPN by the tunnel's dialer.
		return id, []string{host}, nil
	}
	// Every address in the profile's networks: a name can resolve to
	// several, and the first need not be the one behind the VPN.
	var inside []string
	for _, addr := range addrs {
		if ip := addr.Unmap(); in(ip) {
			inside = append(inside, ip.String())
		}
	}
	if len(inside) > 0 {
		return id, inside, nil
	}
	if conn {
		return id, []string{host}, nil
	}
	return "", []string{host}, nil
}

// profileHostname reports whether a connection using the profile has
// this host name.
func (a *App) profileHostname(id, host string) bool {
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return false
	}
	folders, _ := a.db.ListFolders()
	for _, c := range conns {
		if !strings.EqualFold(connectionHost(c), host) {
			continue
		}
		rs := resolver.ResolveWith(c, folders)
		if rs.NetworkProfileID != nil && *rs.NetworkProfileID == id {
			return true
		}
	}
	return false
}

// connectionHost is the host a connection dials: its hostname, or for a
// web bookmark (protocol "web", a whole URL in hostname) the URL's host,
// so a bookmark's site goes into its profile's tunnel even when the name
// resolves outside the profile's networks here.
func connectionHost(c store.Connection) string {
	h := strings.TrimSpace(c.Hostname)
	if c.Protocol != "web" {
		return h
	}
	if !strings.Contains(h, "://") {
		h = "http://" + h
	}
	u, err := neturl.Parse(h)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// ConnectionOpenWeb opens a web bookmark connection (protocol "web", the
// address in hostname): through the browser of the network profile it
// resolves to (inherited from its folders like any setting), else in the
// user's normal browser.
func (a *App) ConnectionOpenWeb(id string) error {
	c, err := a.db.GetConnection(id)
	if err != nil || c == nil {
		return fmt.Errorf("connection %s not found", id)
	}
	if c.Protocol != "web" {
		return errors.New("not a web bookmark")
	}
	url := strings.TrimSpace(c.Hostname)
	if url == "" {
		return errors.New("the bookmark has no address")
	}
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errors.New("only http(s) addresses")
	}
	a.touchRecent(id)
	folders, _ := a.db.ListFolders()
	rs := resolver.ResolveWith(*c, folders)
	if rs.NetworkProfileID != nil && *rs.NetworkProfileID != "" {
		_, err := a.NetworkProfileOpenBrowser(*rs.NetworkProfileID, url)
		return err
	}
	return BrowserOpenURL(url)
}

// NetworkProfileUsage is how many connections and web bookmarks resolve
// to each profile (inherited from folders included), for the profile
// page's "Used by".
type NetworkProfileUsage struct {
	Connections int `json:"connections"`
	Web         int `json:"web"`
}

func (a *App) NetworkProfilesUsage() (map[string]NetworkProfileUsage, error) {
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	folders, _ := a.db.ListFolders()
	out := map[string]NetworkProfileUsage{}
	for _, c := range conns {
		rs := resolver.ResolveWith(c, folders)
		if rs.NetworkProfileID == nil || *rs.NetworkProfileID == "" {
			continue
		}
		u := out[*rs.NetworkProfileID]
		if c.Protocol == "web" {
			u.Web++
		} else {
			u.Connections++
		}
		out[*rs.NetworkProfileID] = u
	}
	return out, nil
}
