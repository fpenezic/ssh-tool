package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/inventory"
	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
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
		if _, err := a.ensureTunnelCtx(ctx, row); err != nil {
			return nil, err
		}
		// The question before the start may have used up the refresh's time.
		var stop context.CancelFunc
		ctx, stop = withDialFloor(ctx, netbirdPeersWait)
		defer stop()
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

// netbirdHostKeyMatches reports whether key is the NetBird SSH server host
// key that NetBird management publishes for the peer at host (its overlay
// IPv4 / IPv6 or FQDN), as the last peer list of any NetBird peers folder
// holds it. NetBird's own client trusts these keys the same way. Only an
// exact match counts: anything else falls through to the known-hosts check
// and its prompt, so a stale or missing list never accepts a key.
func (a *App) netbirdHostKeyMatches(host string, key gossh.PublicKey) bool {
	want := key.Marshal()
	for _, nb := range a.netbirdHostKeys(host) {
		if bytes.Equal(nb.Marshal(), want) {
			return true
		}
	}
	return false
}

// netbirdHostKeys are the NetBird SSH server host keys published for a peer
// at host (overlay IPv4 / IPv6 or FQDN) in the NetBird peers folders' last
// lists. Usually one; two NetBird networks (separate accounts) can hand out
// the same overlay address, so every match counts. Accepting a key from
// any of them is safe: only a server holding that key's private half can
// present it.
func (a *App) netbirdHostKeys(host string) []gossh.PublicKey {
	folders, err := a.db.ListDynamicFolders()
	if err != nil {
		return nil
	}
	var keys []gossh.PublicKey
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	for _, f := range folders {
		if f.Provider != "netbird" {
			continue
		}
		entries, err := a.db.ListDynamicEntries(f.FolderID)
		if err != nil {
			continue
		}
		for _, e := range entries {
			var p struct {
				IP         string `json:"ip"`
				IPv6       string `json:"ipv6"`
				FQDN       string `json:"fqdn"`
				SSHHostKey string `json:"ssh_host_key"`
			}
			if json.Unmarshal(e.Raw, &p) != nil || p.SSHHostKey == "" {
				continue
			}
			if host != p.IP && host != strings.ToLower(p.IPv6) && host != strings.ToLower(p.FQDN) {
				continue
			}
			if pub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(p.SSHHostKey)); err == nil {
				keys = append(keys, pub)
			}
		}
	}
	return keys
}

// netbirdJWTMarker is what a NetBird SSH server that requires a JWT adds
// to its SSH version line (client/ssh/detection in NetBird).
const netbirdJWTMarker = "NetBird-JWT-Required"

// netbirdSSHAuth is sshlayer.TargetAuthHook: for a NetBird peer reached
// through its NetBird profile, it reads the SSH server's version line on a
// probe connection (as NetBird's own client does) and, when the server is
// NetBird SSH requiring a JWT, gets one from the profile's helper (which
// may open the IdP login in the browser) for the password method. Every
// other case adds nothing and the connect goes on as configured.
func (a *App) netbirdSSHAuth(ctx context.Context, settings *store.ResolvedSettings, host string, port int, progress func(string)) (gossh.AuthMethod, error) {
	if settings == nil || settings.NetworkProfileID == nil || len(a.netbirdHostKeys(host)) == 0 {
		return nil, nil
	}
	row, err := a.db.GetNetworkProfile(*settings.NetworkProfileID)
	if err != nil || row == nil {
		return nil, nil
	}
	if pol := parsePolicy(row.ConfigJSON); pol.Kind != kindNetbird || pol.Paused {
		// A paused profile dials directly: no tunnel to probe through,
		// and starting one would defeat the pause.
		return nil, nil
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	auto := parsePolicy(row.ConfigJSON).Mode == wg.ModeAuto
	if auto && (a.vpnNeedsAnswer(row.ID) || a.signInNeeded(row)) {
		// Reached directly and no token needed: nothing to ask about, and no
		// page to sign in on.
		c, derr := a.dialDirectly(ctx, addr)
		if derr == nil {
			// A server that keeps its version line back is reached all the same.
			if !strings.Contains(versionLineOf(c), netbirdJWTMarker) {
				return nil, nil
			}
		}
	}
	t, err := a.ensureTunnelCtx(ctx, row)
	if err != nil {
		var down *vpnLeftDown
		if errors.As(err, &down) {
			if parsePolicy(row.ConfigJSON).Mode == wg.ModeAuto {
				err = &vpnStartError{err} // the direct way was tried too
			}
			return nil, fmt.Errorf("network profile: %w", err) // the connect's own dial would say the same
		}
		var login *tunnelhelper.LoginError
		if errors.As(err, &login) && login.Browser && !(auto && a.reachedDirectly(ctx, addr)) {
			return nil, fmt.Errorf("network profile: %w", err) // that dial would open the page once more
		}
		return nil, nil // the connect's own dial reports it
	}
	// Hold the tunnel for the probe and the login: ensureTunnel's touch
	// lasts 30 s, and the idle stop could end the helper mid-login.
	hold := fmt.Sprintf("netbird-ssh-login:%s:%d", row.ID, time.Now().UnixNano())
	a.wgAcquire(row.ID, hold)
	defer a.wgRelease(hold)
	if !strings.Contains(sshVersionLine(ctx, t, addr), netbirdJWTMarker) {
		return nil, nil
	}
	p := a.nbman.Get(row.ID)
	if p == nil {
		return nil, fmt.Errorf("the NetBird tunnel %s stopped", row.Name)
	}
	if progress != nil {
		progress("NetBird SSH login - finish it in the browser if it opened")
	}
	// The connect context has no deadline (the connect timeout bounds
	// each dial, not the whole connect) and the user's Cancel ends it, so
	// it can carry a browser login; this only bounds the wait.
	tctx, cancel := context.WithTimeout(ctx, netbirdSSHLoginWait)
	defer cancel()
	tok, err := p.SSHToken(tctx)
	if err != nil {
		if strings.Contains(err.Error(), "context deadline exceeded") {
			return nil, fmt.Errorf("NetBird SSH login: no token in time - is the NetBird plugin netbird-v1.10 or newer?")
		}
		return nil, err
	}
	return gossh.Password(tok), nil
}

// netbirdSSHLoginWait bounds the wait for a NetBird SSH token: the helper's
// own browser login gives up after five minutes.
const netbirdSSHLoginWait = 6 * time.Minute

// sshVersionLine dials addr through t and returns the server's SSH
// identification line ("" when none comes within a few seconds).
func sshVersionLine(ctx context.Context, t tunnelDialer, addr string) string {
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c, err := t.DialContext(dctx, "tcp", addr)
	if err != nil {
		return ""
	}
	return versionLineOf(c)
}

// versionLineOf reads it from c and closes that.
func versionLineOf(c net.Conn) string {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	// RFC 4253 4.2: the server may send other lines before the version.
	// Bounded: a peer that streams without newlines cannot grow the read.
	br := bufio.NewReaderSize(io.LimitReader(c, 8<<10), 512)
	for i := 0; i < 10; i++ {
		line, err := br.ReadString('\n')
		if strings.HasPrefix(line, "SSH-") {
			return strings.TrimSpace(line)
		}
		if err != nil {
			return ""
		}
	}
	return ""
}

// dialDirectly is the connect's own direct probe (wgDialerForCtx): bound to
// the physical network card when that is set, so another VPN's route does not
// pass for the direct way.
func (a *App) dialDirectly(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: directProbeTimeout}
	if la := a.physicalDialLocalAddr(); la != nil {
		d.LocalAddr = la
	}
	return d.DialContext(ctx, "tcp", addr)
}

// reachedDirectly reports whether addr takes a connection without the VPN.
func (a *App) reachedDirectly(ctx context.Context, addr string) bool {
	c, err := a.dialDirectly(ctx, addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
