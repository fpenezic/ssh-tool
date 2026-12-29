//go:build !android && !ios

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// VncSession is the IPC payload the frontend needs to open a noVNC RFB
// connection: the loopback ws URL (carrying a single-use token) plus an
// optional RFB password and a display title.
type VncSession struct {
	SessionID string `json:"session_id"`
	WsURL     string `json:"ws_url"`
	// Username + Password pre-fill the credential prompt for security
	// types that need them (Apple ARD wants username+password; plain VNC
	// auth wants password). For a generic connection these default to the
	// connection's resolved SSH username and, if set, its VNC or SSH
	// vault password - so a Mac console behaves like the SSH login. Empty
	// for Proxmox (it auths via the ticket).
	Username string `json:"username"`
	Password string `json:"password"`
	Title    string `json:"title"`
	// Transport tells the frontend HOW the RFB upstream is reached so it can
	// show a meaningful "connecting" message: "direct" (plain TCP dial),
	// "jump:<host>" (dialed from a bastion hop), or "tunnel" (over an SSH
	// loopback forward). Proxmox consoles report "proxmox".
	Transport string `json:"transport"`
}

// VncOpenProxmox opens a console for a Proxmox VM/LXC dynamic entry. It
// resolves the folder's base_url + API token, reads node/vmid/type from
// the entry, and registers a bridge upstream that runs the vncproxy POST
// + vncwebsocket on connect. Returns the ws URL the webview connects to.
func (a *App) VncOpenProxmox(folderID, entryID string) (*VncSession, error) {
	// Its own flag or its folder's, like a connect.
	if err := a.connectionRefusal("dyn:" + entryID); err != nil {
		return nil, err
	}
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return nil, fmt.Errorf("vault is locked")
	}
	entry, err := a.db.GetDynamicEntry(entryID)
	if err != nil {
		return nil, err
	}
	if entry == nil || entry.FolderID != folderID {
		return nil, fmt.Errorf("dynamic entry not found")
	}
	df, err := a.db.GetDynamicFolder(folderID)
	if err != nil {
		return nil, err
	}
	if df == nil || df.Provider != "proxmox" {
		return nil, fmt.Errorf("folder is not a Proxmox dynamic folder")
	}

	// node / vmid / type live in the entry's Raw (the cluster/resources
	// row the provider cached).
	var raw struct {
		Type string `json:"type"`
		Node string `json:"node"`
		VMID int64  `json:"vmid"`
	}
	if err := json.Unmarshal(entry.Raw, &raw); err != nil {
		return nil, fmt.Errorf("decode entry: %w", err)
	}
	if raw.Type != "qemu" && raw.Type != "lxc" && raw.Type != "node" {
		return nil, fmt.Errorf("entry %s is not a VM, container or node console target", entry.Name)
	}
	if raw.Node == "" {
		return nil, fmt.Errorf("entry %s missing node", entry.Name)
	}
	if raw.Type != "node" && raw.VMID == 0 {
		return nil, fmt.Errorf("entry %s missing vmid", entry.Name)
	}

	cfg, err := a.inventory.ResolveConfig(folderID)
	if err != nil {
		return nil, fmt.Errorf("resolve proxmox config: %w", err)
	}
	return a.openProxmoxConsole(folderID, cfg, raw.Node, raw.Type, raw.VMID, entry.Name+" (console)", func() error {
		// By the provider's id: a refresh rewrites the entry rows.
		return a.linkedHostRefusal(&store.DynamicEntryLink{FolderID: folderID, ExternalID: entry.ExternalID})
	})
}

// openProxmoxConsole is the shared core for opening a Proxmox guest/node
// console: resolves the folder's token (+ optional node-shell login),
// builds the upstream, mints the bridge token. Used by both the dynamic-
// entry path and the pinned-connection path.
//
// cfg is the folder's resolved configuration the caller already used (the
// node lookup of a pinned or linked guest): the console opens against the
// same cluster and token, not a second read that a sync pull or an edit
// may have changed in between.
//
// refuse is asked again on every connect of the console: a guest disabled
// while its console was open must not come back through Reconnect.
func (a *App) openProxmoxConsole(folderID string, cfg map[string]any, node, kind string, vmid int64, title string, refuse func() error) (*VncSession, error) {
	baseURL, _ := cfg["base_url"].(string)
	tokenID, _ := cfg["api_token_id"].(string)
	tokenSecret, _ := cfg["api_token_secret"].(string)
	insecure, _ := cfg["insecure_skip_verify"].(bool)

	// Node (host) consoles need a real PVE realm login (the API token is
	// rejected by vncshell). Resolve the optional vnc_credential_id: a
	// password-kind credential whose name is the PVE username
	// (user@realm) and whose vault secret is the password.
	vncUser, vncPass := "", ""
	if credID, _ := cfg["vnc_credential_id"].(string); credID != "" {
		if cred, e := a.db.GetCredential(credID); e == nil && cred != nil {
			vncUser = cred.Name
			if cred.DefaultUsername != nil && *cred.DefaultUsername != "" {
				vncUser = *cred.DefaultUsername
			}
			if cred.VaultKey != nil {
				if p, ok, _ := a.vault.Get(*cred.VaultKey); ok {
					vncPass = p
				}
			}
		}
	}

	// The same route as the folder's inventory fetch: through its network
	// profile when the Proxmox is only reachable over a VPN. Only the
	// route is picked here; the tunnel starts on the first dial, with that
	// dial's context, not inside this call.
	profileID, err := a.inventory.APIProfile(folderID, cfg)
	if err != nil {
		return nil, err
	}
	// Only verified HTTPS ties a new route's peer to the configured host.
	// Without it the console stays on the route it opened on (the profile
	// and whether it was paused, which sends the dial direct).
	peerVerified := !insecure && strings.HasPrefix(strings.ToLower(baseURL), "https://")
	routeAtOpen := a.vncRouteKey(profileID)
	sessionID := "vnc:" + uuid.New().String()
	// Set once the session is registered. The ticket is fetched while
	// opening, before that: those dials neither move a hold (the open takes
	// it) nor count as "closed".
	var registered atomic.Bool
	// The route is chosen again on every dial (the websocket opens later,
	// and on Reconnect) from the folder's saved setting: a profile paused,
	// or a Network for API access changed meanwhile, is followed, not the
	// one captured at open.
	route := func() (string, error) {
		// The folder's saved setting now (Network for API access may have
		// changed since the console opened), not the one read at open.
		// Routing fields only: the endpoint and token captured at open stay,
		// so a vault locked since then does not break a reconnect.
		cur, err := a.inventory.RoutingConfig(folderID)
		if err != nil {
			return "", fmt.Errorf("read proxmox config: %w", err)
		}
		pid, err := a.inventory.APIProfile(folderID, cur)
		if err != nil {
			return "", err
		}
		// The token and the console ticket were issued over the route of
		// the open. Without certificate checks nothing ties another route's
		// peer to the same host, so they are not sent down a new one: the
		// console has to be opened again.
		if !peerVerified && a.vncRouteKey(pid) != routeAtOpen {
			return "", fmt.Errorf("the network for this Proxmox changed since the console opened; close the console and open it again")
		}
		// A closed console's websocket URL must not dial (or start a
		// tunnel) any more.
		if registered.Load() && !a.moveVncTunnelHold(sessionID, pid) {
			return "", fmt.Errorf("console closed")
		}
		return pid, nil
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		pid, err := route()
		if err != nil {
			return nil, err
		}
		if pid == "" {
			var nd net.Dialer
			return nd.DialContext(ctx, network, addr)
		}
		d, err := a.wgDialerForCtx(ctx, pid)
		if err != nil {
			return nil, fmt.Errorf("network profile: %w", err)
		}
		return d(ctx, network, addr)
	}
	// A VPN on the way asks before a request, which has 15 seconds.
	settle := func(ctx context.Context) error {
		pid, err := route()
		if err != nil {
			return err
		}
		return a.settleVPN(ctx, pid, baseURL, false)
	}
	if err := settle(askedNow(context.Background())); err != nil {
		return nil, err
	}
	open, password, err := sshlayer.NewProxmoxVncUpstream(sshlayer.ProxmoxVncTarget{
		BaseURL:     baseURL,
		Node:        node,
		Kind:        kind,
		VMID:        vmid,
		TokenID:     tokenID,
		TokenSecret: tokenSecret,
		Insecure:    insecure,
		Username:    vncUser,
		Password:    vncPass,
		Dial:        dial,
	})
	if err != nil {
		return nil, err
	}
	// Through a network profile the console holds its tunnel until it
	// closes, so the idle stop cannot cut it off mid-session.
	// Reconnect failures (route read, tunnel start, websocket) reach the
	// frontend's error line like the generic console's do.
	recordedOpen := func(ctx context.Context) (sshlayer.VncUpstream, error) {
		if err := refuse(); err != nil {
			a.setVncError(sessionID, err)
			return nil, err
		}
		err := settle(ctx)
		var up sshlayer.VncUpstream
		if err == nil {
			up, err = open(ctx)
		}
		if err != nil {
			a.setVncError(sessionID, err)
			return nil, err
		}
		return up, nil
	}
	vs, err := a.registerVncFor(sessionID, "", recordedOpen, "", password, title, "proxmox", profileID)
	if err == nil {
		registered.Store(true)
	}
	return vs, err
}

// VncOpenPinnedProxmox opens a Proxmox console for a PINNED connection -
// one promoted from a Proxmox dynamic entry. Pinning drops the cached
// entry (with its node/raw), so we recover the link from
// pinned_dynamic_entries (folder + external_id like "qemu:114"/"lxc:110")
// and look up the current node by vmid via /cluster/resources.
func (a *App) VncOpenPinnedProxmox(connectionID string) (*VncSession, error) {
	if err := a.connectionRefusal(connectionID); err != nil {
		return nil, err
	}
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return nil, fmt.Errorf("vault is locked")
	}
	pin, err := a.db.GetPinForConnection(connectionID)
	if err != nil {
		return nil, err
	}
	var linked *store.DynamicEntryLink
	if pin == nil {
		// A connection linked to the guest stands for it the same way.
		l, err := a.db.GetLinkForConnection(connectionID)
		if err != nil {
			return nil, err
		}
		if l != nil {
			// The guest's own Disabled (or its folder's) still decides.
			if err := a.linkedHostRefusal(l); err != nil {
				return nil, err
			}
			linked = l
			pin = &store.PinnedDynamicEntry{FolderID: l.FolderID, ExternalID: l.ExternalID, ConnectionID: connectionID}
		}
	}
	if pin == nil {
		return nil, fmt.Errorf("connection is not a pinned dynamic entry")
	}
	df, err := a.db.GetDynamicFolder(pin.FolderID)
	if err != nil {
		return nil, err
	}
	if df == nil || df.Provider != "proxmox" {
		return nil, fmt.Errorf("pinned connection did not come from a Proxmox folder")
	}
	// external_id is "qemu:<vmid>" or "lxc:<vmid>".
	parts := strings.SplitN(pin.ExternalID, ":", 2)
	if len(parts) != 2 || (parts[0] != "qemu" && parts[0] != "lxc") {
		return nil, fmt.Errorf("pinned entry %q is not a Proxmox guest", pin.ExternalID)
	}
	kind := parts[0]
	vmid, perr := strconv.ParseInt(parts[1], 10, 64)
	if perr != nil || vmid == 0 {
		return nil, fmt.Errorf("pinned entry %q has no vmid", pin.ExternalID)
	}

	// The folder's configuration as read now; checked again before the
	// console opens, so the node found under one cluster is never opened
	// with another's settings (a sync pull or an edit in between).
	stamp, err := a.db.DynamicFolderStamp(pin.FolderID)
	if err != nil {
		return nil, err
	}
	cfg, err := a.inventory.ResolveConfig(pin.FolderID)
	if err != nil {
		return nil, fmt.Errorf("resolve proxmox config: %w", err)
	}
	baseURL, _ := cfg["base_url"].(string)
	tokenID, _ := cfg["api_token_id"].(string)
	tokenSecret, _ := cfg["api_token_secret"].(string)
	if baseURL == "" || tokenID == "" || tokenSecret == "" {
		return nil, fmt.Errorf("proxmox folder is missing its URL or API token")
	}
	// The node lookup goes the folder's route too; a tunnel it needs starts
	// on the dial, with the lookup's context.
	pid, err := a.inventory.APIProfile(pin.FolderID, cfg)
	if err != nil {
		return nil, err
	}
	var dial func(ctx context.Context, network, addr string) (net.Conn, error)
	if pid != "" {
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			d, err := a.wgDialerForCtx(ctx, pid)
			if err != nil {
				return nil, fmt.Errorf("network profile: %w", err)
			}
			return d(ctx, network, addr)
		}
	}
	if err := a.settleVPN(askedFor(context.Background(), connectionID), pid, baseURL, false); err != nil {
		return nil, err
	}
	node, err := sshlayer.ProxmoxNodeForVMID(baseURL, tokenID, tokenSecret, vmid,
		boolOf(cfg["insecure_skip_verify"]), dial)
	if err != nil {
		return nil, err
	}

	if now, err := a.db.DynamicFolderStamp(pin.FolderID); err != nil {
		return nil, err
	} else if now != stamp {
		return nil, fmt.Errorf("the Proxmox folder's settings changed while the console was opening; open it again")
	}
	conn, _ := a.db.GetConnection(connectionID)
	title := "console"
	if conn != nil {
		title = conn.Name + " (console)"
	}
	return a.openProxmoxConsole(pin.FolderID, cfg, node, kind, vmid, title, func() error {
		if err := a.connectionRefusal(connectionID); err != nil {
			return err
		}
		if linked != nil {
			return a.linkedHostRefusal(linked)
		}
		return nil
	})
}

func boolOf(v any) bool { b, _ := v.(bool); return b }

// VncOpenConnection opens a console for a generic (non-Proxmox) saved
// connection. Resolves vnc_port + vnc_use_tunnel + the optional vault
// VNC password. When tunneling, it opens a dedicated SSH session the
// console owns (torn down on VncClose) and dials the RFB port through
// it; otherwise it dials host:vnc_port directly.
func (a *App) VncOpenConnection(connectionID string) (*VncSession, error) {
	settings, err := resolver.ResolveConnection(a.db, connectionID)
	if err != nil {
		return nil, err
	}
	if err := disabledRefusal(settings); err != nil {
		return nil, err
	}
	if settings.Hostname == "" {
		return nil, fmt.Errorf("connection has no hostname")
	}
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return nil, err
	}

	// Prefill the credential prompt like the SSH login does. Username is
	// the resolved SSH username (Apple ARD wants one, and a Mac's VNC
	// login is usually the same account). Password prefers a VNC-specific
	// vault entry, falling back to the SSH password so the common
	// "same login as SSH" case fills in automatically. Both are only
	// SUGGESTIONS in the prompt - the user can override.
	username := ""
	if settings.Username != nil {
		username = *settings.Username
	} else if settings.AuthRef != nil {
		if cred, e := a.db.GetCredential(*settings.AuthRef); e == nil && cred.DefaultUsername != nil {
			username = *cred.DefaultUsername
		}
	}

	password := ""
	vaultUnlocked := a.vault.Status().Kind == creds.StatusUnlocked
	if conn.VncPasswordVaultKey != nil {
		if !vaultUnlocked {
			return nil, fmt.Errorf("vault is locked")
		}
		if p, ok, _ := a.vault.Get(*conn.VncPasswordVaultKey); ok {
			password = p
		}
	}
	// No VNC-specific password: reuse the SSH password if one is stored.
	if password == "" && vaultUnlocked && conn.PasswordVaultKey != nil {
		if p, ok, _ := a.vault.Get(*conn.PasswordVaultKey); ok {
			password = p
		}
	}

	port := settings.VncPort
	if port == 0 {
		port = 5900
	}
	title := conn.Name + " (VNC)"

	// The SSH connect (tunnel or jump chain) must NOT happen here: this is
	// the VncOpenConnection IPC handler, and Wails serialises IPC calls -
	// a blocking SSH handshake (or a slow/failing jump dialing for the full
	// timeout) freezes every subsequent IPC, locking the whole UI. So the
	// dial is deferred into the lazy `open` factory, which the bridge calls
	// on a its own goroutine when the webview actually connects. The owned
	// session / chain cleanup is recorded so VncClose tears it down.
	var open func(ctx context.Context) (sshlayer.VncUpstream, error)
	// The console's id is minted first, so the lazy factory hands its
	// session / cleanup to THIS console (setVncOwned) - not to whichever
	// console of the same connection a map walk finds first.
	connID := connectionID
	sessionID := "vnc:" + uuid.New().String()

	// The console dials when its page is up, which can be after the others opened
	// with it are through: the first dial began with this call.
	began := askedFor(context.Background(), connID)
	var dialled atomic.Bool
	asOpened := func(ctx context.Context) context.Context {
		if dialled.Swap(true) {
			return askedNow(ctx) // Reconnect
		}
		at, _ := sshlayer.AskedAt(began)
		return sshlayer.AskedSince(ctx, at)
	}
	if settings.VncUseTunnel {
		// Dial the RFB port on the remote's loopback through SSH. Open a
		// dedicated session the console owns - we don't reuse a terminal
		// tab's session so closing the console can't kill a live shell,
		// and a terminal tab dropping can't kill the console.
		if a.vault.Status().Kind != creds.StatusUnlocked {
			return nil, fmt.Errorf("vault is locked")
		}
		if settings.AuthRef == nil && settings.PasswordOverride == nil {
			if conn.PasswordVaultKey != nil {
				if p, ok, _ := a.vault.Get(*conn.PasswordVaultKey); ok && p != "" {
					settings.PasswordOverride = &p
				}
			}
		}
		if settings.Username == nil && settings.AuthRef != nil {
			if cred, e := a.db.GetCredential(*settings.AuthRef); e == nil && cred.DefaultUsername != nil {
				settings.Username = cred.DefaultUsername
			}
		}
		if settings.AuthRef == nil && settings.PasswordOverride == nil {
			return nil, fmt.Errorf("VNC tunnel needs SSH credentials on the connection")
		}
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		// The resolved flag is about the connection's default action; the
		// VNC bridge keeps opening its session the way it always has.
		settings.TunnelOnly = false
		// The bridge's shell is never shown: no Become prompt, no tmux.
		settings.BecomeUser, settings.TmuxSession = "", ""
		open = func(ctx context.Context) (sshlayer.VncUpstream, error) {
			// A reconnect of a console opened before the host was disabled.
			if err := a.connectionRefusal(connID); err != nil {
				a.setVncError(sessionID, err)
				return nil, err
			}
			sink := vncNullSink{}
			// ctx: a websocket that goes away cancels a pending connect.
			sess, e := sshlayer.Connect(asOpened(ctx), a.db, a.vault, settings, sink, a.makeHostKeyCallback(), a.makeAlgoLookup(), 0, nil)
			if e != nil {
				err := fmt.Errorf("vnc ssh tunnel connect: %w", e)
				a.setVncError(sessionID, err)
				return nil, err
			}
			client := sess.TargetClient()
			if client == nil {
				sess.Disconnect()
				err := fmt.Errorf("vnc tunnel: no live ssh client")
				a.setVncError(sessionID, err)
				return nil, err
			}
			a.setVncOwned(sessionID, sess, nil)
			up, derr := sshlayer.NewSSHClientUpstream(client, addr)(ctx)
			if derr != nil {
				sess.Disconnect()
				a.setVncError(sessionID, fmt.Errorf("vnc tunnel dial %s: %w", addr, derr))
				return nil, derr
			}
			return up, nil
		}
	} else {
		// Direct (non-loopback) RFB. If the connection has a jump host the
		// VNC target usually isn't routable from here - only from the
		// bastion - which is why a direct net.Dial failed and the user had
		// to be on the VPN. Route the RFB dial through the jump chain when
		// one exists (we SSH the bastion(s) and dial host:port from there;
		// the VNC host itself need not run sshd). No jump -> plain dial.
		addr := fmt.Sprintf("%s:%d", settings.Hostname, port)
		open = func(ctx context.Context) (sshlayer.VncUpstream, error) {
			if err := a.connectionRefusal(connID); err != nil {
				a.setVncError(sessionID, err)
				return nil, err
			}
			ctx = asOpened(ctx)
			// The user opened this console: a jump host may ask for its login.
			jumpClient, jumpCleanup, _, jerr := sshlayer.BuildJumpChainVia(sshlayer.WithPrompts(ctx),
				a.db, a.vault, settings, a.makeHostKeyCallback(), a.makeAlgoLookup(), 0)
			if jerr != nil {
				e := fmt.Errorf("vnc jump connect: %w", jerr)
				a.setVncError(sessionID, e)
				return nil, e
			}
			if jumpClient == nil {
				// No jump host - TCP dial, honouring a network profile so a
				// host reachable only over the connection's userspace WireGuard
				// tunnel is dialed through it (a plain net.Dial ignored WG).
				up, derr := sshlayer.NewProfileTCPUpstream(settings, addr)(ctx)
				if derr != nil {
					a.setVncError(sessionID, fmt.Errorf("vnc direct dial %s: %w", addr, derr))
				}
				return up, derr
			}
			a.setVncOwned(sessionID, nil, jumpCleanup)
			up, derr := sshlayer.NewSSHClientUpstream(jumpClient, addr)(ctx)
			if derr != nil {
				jumpCleanup()
				a.setVncError(sessionID, fmt.Errorf("vnc dial %s via jump: %w", addr, derr))
				return nil, derr
			}
			return up, nil
		}
	}

	// Describe the transport for the frontend's connecting message. The
	// jump-vs-direct branch above is decided at dial time inside `open`, but
	// it follows directly from whether the connection has a jump host, so we
	// can label it now.
	transport := "direct"
	if settings.VncUseTunnel {
		transport = "tunnel"
	} else if settings.JumpHost != nil {
		transport = "jump:" + settings.JumpHost.Hostname
	}
	wgProfileID := ""
	if settings.NetworkProfileID != nil {
		wgProfileID = *settings.NetworkProfileID
	}
	return a.registerVncFor(sessionID, connID, open, username, password, title, transport, wgProfileID)
}

// setVncOwned records the SSH session / chain-cleanup a lazy VNC upstream
// created, keyed by connectionID, so VncClose can tear it down. The lazy
// factory runs after the session id is minted, so we match on connectionID
// (the title carries it) - look up the live VNC session for this connection
// and attach. Best-effort: if the console was already closed, we close the
// just-created resources immediately.
// setVncError records the most recent upstream-open failure for the live
// console of a connection, so VncLastError can surface it to the frontend
// (noVNC only delivers a bare close, not the reason). Keyed by connectionID
// like setVncOwned, since the sessionID is minted after the open factory.
func (a *App) setVncError(sessionID string, err error) {
	if err == nil {
		return
	}
	a.vncMu.Lock()
	defer a.vncMu.Unlock()
	if m := a.vncSessions[sessionID]; m != nil {
		m.lastErr = err.Error()
	}
}

// VncLastError returns (and clears) the last upstream-open error for a
// console, by sessionID. The frontend calls this when a console
// disconnects/closes while still connecting, to show WHY (e.g. a jump-host
// auth failure) instead of a generic "connection closed". Empty if none.
func (a *App) VncLastError(sessionID string) string {
	a.vncMu.Lock()
	defer a.vncMu.Unlock()
	m := a.vncSessions[sessionID]
	if m == nil {
		return ""
	}
	e := m.lastErr
	m.lastErr = ""
	return e
}

func (a *App) setVncOwned(sessionID string, sess *sshlayer.Session, cleanup func()) {
	a.vncMu.Lock()
	m := a.vncSessions[sessionID]
	var oldSess *sshlayer.Session
	var oldCleanup func()
	if m != nil {
		// A reconnect of the same console (websocket again, tab tear-off)
		// runs open again: what the previous run opened is closed, not
		// leaked until the app quits.
		if sess != nil {
			oldSess, m.ownedSession = m.ownedSession, sess
		}
		if cleanup != nil {
			oldCleanup, m.ownedCleanup = m.ownedCleanup, cleanup
		}
	}
	a.vncMu.Unlock()
	if m == nil {
		// The console is already closed (closed while connecting): what
		// the factory just opened has no owner - close it.
		if sess != nil {
			sess.Disconnect()
		}
		if cleanup != nil {
			cleanup()
		}
		return
	}
	if oldSess != nil && oldSess != sess {
		oldSess.Disconnect()
	}
	if oldCleanup != nil {
		oldCleanup()
	}
}

// registerVncFor stores the upstream factory under sessionID, mints the
// first ws token and returns the payload. connectionID is the owning
// connection on the generic path, so its lazy upstream factory can attach
// the session / cleanup it creates (see setVncOwned); a Proxmox console
// passes "" and, when it goes through a network profile, wgProfileID.
func (a *App) registerVncFor(sessionID, connectionID string, open func(ctx context.Context) (sshlayer.VncUpstream, error), username, password, title, transport, wgProfileID string) (*VncSession, error) {
	wsURL, err := a.vncBridge.Mint(open)
	if err != nil {
		return nil, err
	}
	// A console dialing through a network profile holds the tunnel up for
	// its whole lifetime, so the idle-stop can't tear it down mid-session
	// (the 30s wgTouch from the dial alone is not enough). Released in
	// VncClose.
	a.vncMu.Lock()
	if wgProfileID != "" {
		a.wgAcquireFor(wgProfileID, sessionID, title)
	}
	a.vncSessions[sessionID] = &vncSessionMeta{
		title:        title,
		username:     username,
		password:     password,
		connectionID: connectionID,
		transport:    transport,
		open:         open,
		wgProfileID:  wgProfileID,
	}
	a.vncMu.Unlock()
	return &VncSession{SessionID: sessionID, WsURL: wsURL, Username: username, Password: password, Title: title, Transport: transport}, nil
}

// VncClose tears down a console: drops the metadata and disconnects any
// SSH session the console owned (the tunnel). The bridge token is
// single-use and already consumed or GC'd.
// closeVncConsole ends a console from shared code (endDetachedSession);
// VNC is desktop-only, mobile has a no-op.
func (a *App) closeVncConsole(sessionID string) { a.VncClose(sessionID) }

func (a *App) VncClose(sessionID string) {
	a.vncMu.Lock()
	m := a.vncSessions[sessionID]
	delete(a.vncSessions, sessionID)
	// Under vncMu, as moveVncTunnelHold changes it: a hold moved by a dial
	// racing this close is either released here or never taken.
	if m != nil && m.wgProfileID != "" {
		a.wgRelease(sessionID)
	}
	a.vncMu.Unlock()
	if m != nil {
		if m.ownedSession != nil {
			m.ownedSession.Disconnect()
		}
		if m.ownedCleanup != nil {
			m.ownedCleanup()
		}
	}
}

// VncSessionList returns every live VNC console with a freshly-minted ws
// token. A detached window calls this after a tab tear-off to re-register
// its VNC tabs and reconnect noVNC - mirrors LocalShellList for PTYs.
func (a *App) VncSessionList() ([]VncSession, error) {
	a.vncMu.Lock()
	defer a.vncMu.Unlock()
	out := make([]VncSession, 0, len(a.vncSessions))
	for id, m := range a.vncSessions {
		wsURL, err := a.vncBridge.Mint(m.open)
		if err != nil {
			log.Printf("vnc list: mint %s: %v", id, err)
			continue
		}
		out = append(out, VncSession{
			SessionID: id,
			WsURL:     wsURL,
			Username:  m.username,
			Password:  m.password,
			Title:     m.title,
			Transport: m.transport,
		})
	}
	return out, nil
}

// SetConnectionVncPassword stores the RFB password for a connection in
// the vault and records the key on the connection row.
func (a *App) SetConnectionVncPassword(connectionID, password string) error {
	defer creds.EditPair()()
	vaultKey := "conn_vnc_pass:" + connectionID
	if err := a.vault.Put(vaultKey, password); err != nil {
		return fmt.Errorf("vault put: %w", err)
	}
	return a.db.SetConnectionVncPasswordKey(connectionID, vaultKey)
}

// ClearConnectionVncPassword removes the stored VNC password.
func (a *App) ClearConnectionVncPassword(connectionID string) error {
	defer creds.EditPair()()
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return err
	}
	if conn.VncPasswordVaultKey != nil {
		if err := a.vault.DeleteStored(*conn.VncPasswordVaultKey); err != nil {
			return err
		}
	}
	return a.db.ClearConnectionVncPasswordKey(connectionID)
}

// GetConnectionHasVncPassword reports whether a VNC password is stored.
func (a *App) GetConnectionHasVncPassword(connectionID string) bool {
	conn, err := a.db.GetConnection(connectionID)
	if err != nil {
		return false
	}
	return conn.VncPasswordVaultKey != nil
}

// vncNullSink is an EventSink that drops everything - the VNC tunnel SSH
// session has no terminal, so its state/output events go nowhere.
type vncNullSink struct{}

func (vncNullSink) EmitState(string, sshlayer.SessionState) {}
func (vncNullSink) EmitOutput(string, []byte, uint64)       {}
func (vncNullSink) EmitExitStatus(string, uint32)           {}
func (vncNullSink) EmitDebug(string, string)                {}

// ClipboardGetText reads the OS clipboard via the native Wails clipboard.
// The webview's navigator.clipboard.readText() is blocked over a canvas
// (no secure context / user-gesture path), so the VNC console reads the
// clipboard through this instead to paste into the remote.
func (a *App) ClipboardGetText() string {
	if a.app == nil {
		return ""
	}
	text, _ := a.app.Clipboard.Text()
	return text
}

// ClipboardSetText writes text to the OS clipboard via Wails. The VNC
// console uses it to mirror the remote's RFB cut-text (copy from the
// remote desktop) into the local clipboard.
func (a *App) ClipboardSetText(text string) bool {
	if a.app == nil {
		return false
	}
	return a.app.Clipboard.SetText(text)
}

// moveVncTunnelHold keeps a console's tunnel hold on the profile it dials
// through now: when the folder's route changed since the console opened
// (profile A to B, none to B, or to Direct), the hold moves with it, so B
// does not idle-stop under an open console and A is not held for nothing.
//
// The whole move runs under vncMu, as VncClose's release does, so a close
// racing a dial either releases the moved hold or the move finds the
// session gone and takes none. False when the console is closed.
// vncRouteKey names the route a Proxmox console dial takes on a profile:
// "" direct, the id, or the id marked paused (a paused profile dials
// directly under the same id).
func (a *App) vncRouteKey(profileID string) string {
	if profileID == "" {
		return ""
	}
	if row, err := a.db.GetNetworkProfile(profileID); err == nil && parsePolicy(row.ConfigJSON).Paused {
		return profileID + ":paused"
	}
	return profileID
}

func (a *App) moveVncTunnelHold(sessionID, profileID string) bool {
	a.vncMu.Lock()
	defer a.vncMu.Unlock()
	m := a.vncSessions[sessionID]
	if m == nil {
		return false
	}
	if m.wgProfileID == profileID {
		return true
	}
	if m.wgProfileID != "" {
		a.wgRelease(sessionID)
	}
	m.wgProfileID = profileID
	if profileID != "" {
		a.wgAcquireFor(profileID, sessionID, m.title)
	}
	return true
}
