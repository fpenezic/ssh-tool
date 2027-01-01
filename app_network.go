package main

// Network profiles: userspace WireGuard tunnels (internal/wg) that a
// connection or folder can select via the inheritable
// network_profile_id setting. The SSH layer's FirstHopDialerHook
// (wired in initialise) calls ensureWgTunnel on connect.
//
// Secret handling mirrors credentials: the DB row carries the
// secretless profile JSON, the vault holds the interface private key
// under wg_private_key:<id> and per-peer preshared keys under
// wg_psk:<id>:<peer_public_key>.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"log"
	"net"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/inventory"
	"ssh-tool/internal/presence"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

// directProbeTimeout is how long ModeAuto waits for a direct TCP dial
// before deciding the host is only reachable through the tunnel.
const directProbeTimeout = 3 * time.Second

// tunnelDialFloor is the least time a dial through a tunnel that was just
// started gets, whatever the connect deadline has left.
const tunnelDialFloor = 10 * time.Second

// withDialFloor returns ctx with at least floor left before its deadline.
// A ctx with less gets a deadline floor from now. The connect itself can
// still end it: the connect's context from before the hop timeout
// (sshlayer.ConnectCtxKey) is watched when there is one, so a Cancel
// arriving after the hop deadline passed still stops the dial; without it
// an explicit cancel of ctx does.
func withDialFloor(ctx context.Context, floor time.Duration) (context.Context, context.CancelFunc) {
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) >= floor {
		return ctx, func() {}
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), floor)
	var stop func() bool
	if outer, ok := ctx.Value(sshlayer.ConnectCtxKey{}).(context.Context); ok && outer != nil {
		stop = context.AfterFunc(outer, cancel)
	} else {
		stop = context.AfterFunc(ctx, func() {
			if errors.Is(ctx.Err(), context.Canceled) {
				cancel()
			}
		})
	}
	return c, func() { stop(); cancel() }
}

// Profile kinds. The stored config JSON carries "kind"; absent means
// wireguard (pre-netbird profiles have no field).
const (
	kindWireguard = "wireguard"
	kindNetbird   = "netbird"
	kindTailscale = "tailscale"
)

// NetbirdConfig is the stored (secretless) NetBird profile: the setup
// key lives in the referenced api_token credential, registration
// state under DataDir/netbird/<profileID>/.
type NetbirdConfig struct {
	Kind                 string `json:"kind"` // "netbird"
	ManagementURL        string `json:"management_url"`
	DeviceName           string `json:"device_name"`
	SetupKeyCredentialID string `json:"setup_key_credential_id"`
	// Login is how this machine joins: "" with the setup key, "browser"
	// through the account's sign-in page (app_vpn_signin.go).
	Login string `json:"login,omitempty"`
	Mode                 string `json:"mode,omitempty"`
	Paused               bool   `json:"paused,omitempty"`
}

// TailscaleConfig is the stored (secretless) Tailscale profile: the
// auth key lives in the referenced api_token credential, node state
// under DataDir/tailscale/<profileID>/. ControlURL is blank for
// Tailscale's own control plane, set for a self-hosted Headscale.
type TailscaleConfig struct {
	Kind                string `json:"kind"` // "tailscale"
	ControlURL          string `json:"control_url"`
	Hostname            string `json:"hostname"`
	AuthKeyCredentialID string `json:"auth_key_credential_id"`
	// Login: see NetbirdConfig.Login.
	Login string `json:"login,omitempty"`
	Mode                string `json:"mode,omitempty"`
	Paused              bool   `json:"paused,omitempty"`
}

// profilePolicy is the kind/mode/paused triple every profile kind
// shares; parsed from the config JSON without caring about the rest.
type profilePolicy struct {
	Kind   string `json:"kind"`
	Mode   string `json:"mode"`
	Paused bool   `json:"paused"`
	// IdleStopMinutes overrides the global idle stop for this profile:
	// nil = global, 0 = at once, -1 = never.
	IdleStopMinutes *int `json:"idle_stop_minutes,omitempty"`
	// OnDemand: what to do when something needs the VPN while it is down
	// (app_vpn_ondemand.go).
	OnDemand string `json:"on_demand,omitempty"`
}

// idleStopNever keeps a tunnel up until it is stopped by hand or the
// app quits.
const idleStopNever = -1

// idleStopSettingKey holds the global idle stop in minutes (same
// encoding as the per-profile override); unset means wgLinger.
const idleStopSettingKey = "network_idle_stop_minutes"

// idleStopFor resolves how long the profile's tunnel lingers after its
// last session closes: the profile override, else the global setting,
// else wgLinger. ok=false means never stop.
func (a *App) idleStopFor(p profilePolicy) (time.Duration, bool) {
	m := p.IdleStopMinutes
	if m == nil {
		if v, ok, _ := a.db.GetSetting(idleStopSettingKey); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				m = &n
			}
		}
	}
	switch {
	case m == nil:
		return wgLinger, true
	case *m < 0:
		return 0, false
	default:
		return time.Duration(*m) * time.Minute, true
	}
}

// carryIdleStop copies the shared per-profile fields (idle_stop_minutes,
// local_proxy, last_routes) from a profile's old config
// JSON into a freshly marshalled one. The edit paths rebuild the config
// from a typed struct per kind, which knows nothing about this shared
// field and would silently reset it to the default.
// netbirdKeyFromCommand is the key of a stored secret that holds the
// whole command the NetBird dashboard shows for a new peer
// ("netbird up --management-url ... --setup-key KEY"); any other secret
// is returned as it is.
func netbirdKeyFromCommand(secret string) string {
	// The last flag wins, as on NetBird's own command line; a shell
	// comment is not part of the command. A flag given with no value makes
	// the key empty (refused by the caller), not the whole command.
	key, found := "", false
	f := strings.Fields(secret)
	for i, w := range f {
		if strings.HasPrefix(w, "#") {
			break
		}
		for _, n := range []string{"--setup-key", "-k"} {
			if w == n {
				found, key = true, ""
				if i+1 < len(f) && !strings.HasPrefix(f[i+1], "-") && !strings.HasPrefix(f[i+1], "#") {
					key = strings.Trim(f[i+1], `"'`)
				}
			} else if v, ok := strings.CutPrefix(w, n+"="); ok {
				found, key = true, strings.Trim(v, `"'`)
			}
		}
	}
	if !found {
		return secret
	}
	return key
}

// netbirdKeyProblem says what is wrong with a NetBird setup key by its
// shape ("" = nothing it can tell): a personal access token (nbp_...) is
// the usual mix-up, and NetBird refuses it as "setup key is invalid"
// after a minute of retries. A setup key is a UUID; one that is not is
// let through (only the server can tell, and a one-time key looks the
// same as a reusable one).
func netbirdKeyProblem(key string) string {
	k := strings.TrimSpace(key)
	if strings.HasPrefix(strings.ToLower(k), "nbp_") {
		return "this is a NetBird personal access token (nbp_...), not a setup key - create a setup key in the NetBird dashboard (Setup Keys) and store that"
	}
	return ""
}

// helperInfoOptions remembers what a NetBird / Tailscale helper reports
// about its tunnel (routes, DNS domains - the app proxy routes names by
// them), as the OpenConnect, OpenVPN and Check Point profiles do. A
// helper that sends no info event changes nothing.
func helperInfoOptions(a *App, id, name string) tunnelhelper.Options {
	return tunnelhelper.Options{
		OnInfo: func(p *tunnelhelper.Proc) {
			a.rememberGateway(id, p.Info())
			EventsEmit("network_tunnel_changed", id)
		},
		// NetBird: a new peer list refreshes the profile's peers folders.
		OnPeers: func(*tunnelhelper.Proc) { a.refreshNetbirdFolders(id) },
		// NetBird: the IdP login for a NetBird SSH token.
		OnOpenURL: func(u string) { a.openHelperLogin("network profile "+name, u) },
	}
}

func carryIdleStop(oldJSON, newJSON string) string {
	var old map[string]json.RawMessage
	if json.Unmarshal([]byte(oldJSON), &old) != nil {
		return newJSON
	}
	m := map[string]json.RawMessage{}
	if json.Unmarshal([]byte(newJSON), &m) != nil {
		return newJSON
	}
	// Per-profile settings kept outside the typed edit forms: the idle
	// stop override, the local proxy and the routes and DNS domains it
	// last learned.
	carried := false
	for _, k := range []string{"idle_stop_minutes", "on_demand", "local_proxy", "last_routes", "last_domains", "last_search_domains"} {
		if old[k] != nil {
			m[k] = old[k]
			carried = true
		}
	}
	if !carried {
		return newJSON
	}
	out, err := json.Marshal(m)
	if err != nil {
		return newJSON
	}
	return string(out)
}

func parsePolicy(configJSON string) profilePolicy {
	var p profilePolicy
	_ = json.Unmarshal([]byte(configJSON), &p)
	if p.Kind == "" {
		p.Kind = kindWireguard
	}
	return p
}

// tunnelDialer is what both tunnel kinds hand the SSH layer.
type tunnelDialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// ensureTunnel starts (or reuses) the profile's tunnel regardless of
// kind and leaves a wgTouch hold - see ensureWgTunnel for why.
//
// row may be old: the direct probe and a login prompt take seconds, and the
// profile can be paused or deleted meanwhile. The saved profile is read
// before the start, and again after it: a Pause that ran in between found no
// tunnel to stop yet, so the start takes it down itself.
func (a *App) ensureTunnel(row *store.NetworkProfile) (tunnelDialer, error) {
	return a.ensureTunnelSince(row, time.Now())
}

// ensureTunnelSince: asked is when the caller began, before it looked whether
// the VPN was disconnected by hand.
func (a *App) ensureTunnelSince(row *store.NetworkProfile, asked time.Time) (tunnelDialer, error) {
	return a.startAllowedSince(row.ID, asked, func() (tunnelDialer, error) { return a.ensureTunnelKind(row) })
}

func (a *App) startAllowed(id string, start func() (tunnelDialer, error)) (tunnelDialer, error) {
	return a.startAllowedSince(id, time.Now(), start)
}

func (a *App) startAllowedSince(id string, asked time.Time, start func() (tunnelDialer, error)) (tunnelDialer, error) {
	if err := a.tunnelAllowed(id); err != nil {
		return nil, err
	}
	defer vpnStarting(id)()
	t, err := start()
	if err != nil {
		return nil, err
	}
	err = a.tunnelAllowed(id)
	if err == nil && !tunnelStartedSince(id, asked) {
		err = errStoppedByUser // Disconnect came while this one was under way
	}
	if err != nil {
		// Only the tunnel this start brought up: resumed meanwhile, the
		// profile may already run another one.
		if a.isRunningTunnel(id, t) {
			a.tunnelStop(id)
			EventsEmit("network_tunnel_changed", id)
		}
		return nil, err
	}
	return t, nil
}

// isRunningTunnel reports whether t is the tunnel the profile runs now.
func (a *App) isRunningTunnel(id string, t tunnelDialer) bool {
	if w := a.wgman.Get(id); w != nil && tunnelDialer(w) == t {
		return true
	}
	p := a.nbman.Get(id)
	return p != nil && tunnelDialer(p) == t
}

// errProfilePaused: connections of a paused profile dial directly and its
// tunnel stays down.
var errProfilePaused = errors.New("the network profile is paused")

// tunnelAllowed refuses a tunnel for a profile that is paused or gone now.
func (a *App) tunnelAllowed(id string) error {
	now, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return err
	}
	if now == nil {
		return fmt.Errorf("the network profile was deleted")
	}
	if parsePolicy(now.ConfigJSON).Paused {
		return errProfilePaused
	}
	return nil
}

func (a *App) ensureTunnelKind(row *store.NetworkProfile) (tunnelDialer, error) {
	kind := parsePolicy(row.ConfigJSON).Kind
	if err := pluginKindUnsupported(kind); err != nil {
		return nil, err
	}
	switch kind {
	case kindNetbird:
		return a.ensureNetbirdTunnel(row)
	case kindTailscale:
		return a.ensureTailscaleTunnel(row)
	case kindOpenConnect:
		return a.ensureOpenConnectTunnel(row)
	case kindOpenVPN:
		return a.ensureOpenVPNTunnel(row)
	case kindCheckpoint:
		return a.ensureCheckpointTunnel(row)
	default:
		return a.ensureWgTunnel(row.ID)
	}
}

// pluginKindTitles names the profile kinds that run as a plugin process.
var pluginKindTitles = map[string]string{
	kindNetbird: "NetBird", kindTailscale: "Tailscale", kindOpenConnect: "OpenConnect",
	kindOpenVPN: "OpenVPN", kindCheckpoint: "Check Point",
}

// pluginKindUnsupported is non-nil on android / iOS for a plugin-backed
// kind: the OS cannot spawn the plugin process (gotcha 39), so a synced
// profile of that kind can never bring its tunnel up there. Without
// this the connect failed with "plugin is not installed - download it",
// which mobile cannot do.
func pluginKindUnsupported(kind string) error {
	if runtime.GOOS != "android" && runtime.GOOS != "ios" {
		return nil
	}
	t, ok := pluginKindTitles[kind]
	if !ok {
		return nil
	}
	return fmt.Errorf("%s profiles do not run on mobile: connect with the official VPN app as the system VPN and set the profile's mode to auto", t)
}

// pluginMissingNoted holds the profiles whose missing plugin the user was
// told about in this run.
var pluginMissingNoted sync.Map

// notePluginMissing tells the user, once per profile per run, that an
// auto-mode connect went directly because the profile's plugin is not
// installed. Auto mode only looks for the plugin when the direct dial
// fails, so a host reachable without the VPN connected with no word that
// the profile could never have brought its tunnel up.
func (a *App) notePluginMissing(row *store.NetworkProfile, kind string) {
	title, ok := pluginKindTitles[kind]
	if !ok {
		return
	}
	if _, installed := pluginPath(kind); installed {
		return
	}
	if _, seen := pluginMissingNoted.LoadOrStore(row.ID, true); seen {
		return
	}
	log.Printf("net: profile %s: %s plugin not installed, connected directly", row.Name, title)
	EventsEmit("network_notice", map[string]string{
		"level":      "warn",
		"profile_id": row.ID,
		"message":    fmt.Sprintf("VPN profile %s: the %s plugin is not installed - connected directly. Click to open the profile.", row.Name, title),
	})
}

// tunnelStop stops whichever manager runs the profile's tunnel and
// releases its presence claim so other synced machines see it free.
func (a *App) tunnelStop(profileID string) {
	a.wgman.Stop(profileID)
	a.nbman.Stop(profileID) // ends an OpenConnect session at the gateway too
	ocSessionSet(profileID, "", "")
	go a.presenceClear(profileID)
}

// WgBindPhysicalGet reports whether physical-NIC source binding is on.
func (a *App) WgBindPhysicalGet() bool {
	return a.boolSetting("wg_bind_physical")
}

// WgBindPhysicalSet toggles physical-NIC source binding and persists it. Any
// running WireGuard tunnels are restarted so the new bind takes effect
// immediately (the device's bind is fixed at creation). Connections dialing
// through a restarted tunnel reconnect on their own, same as any tunnel bounce.
func (a *App) WgBindPhysicalSet(on bool) error {
	if err := a.db.SetSetting("wg_bind_physical", boolStr(on)); err != nil {
		return err
	}
	a.wgman.SetBindPhysical(on)
	// Restart any running WG tunnels so they pick up the new bind. Snapshot the
	// running profile ids, stop them, and re-ensure each from its stored config.
	for _, id := range a.wgman.RunningIDs() {
		a.wgman.Stop(id)
		row, err := a.db.GetNetworkProfile(id)
		if err == nil {
			_, err = a.ensureTunnel(row)
		}
		if err != nil {
			log.Printf("wg: restart %s after bind toggle: %v", id, err)
		}
	}
	EventsEmit("network_tunnel_changed", "")
	return nil
}

// tunnelStatus merges both managers' views into the wg.Status shape
// the UI renders.
func (a *App) tunnelStatus(profileID string) wg.Status {
	if st := a.wgman.Status(profileID); st.Running {
		return st
	}
	if hs := a.nbman.Status(profileID); hs.Running {
		return wg.Status{ProfileID: profileID, Running: true, StartedAt: hs.StartedAt, Peers: hs.Peers}
	}
	return wg.Status{ProfileID: profileID}
}

// netbirdStateDir is where the helper keeps a profile's registration
// state (device keys). Removed on profile delete.
func netbirdStateDir(profileID string) string {
	return filepath.Join(store.DataDir(), "netbird", profileID)
}

func tailscaleStateDir(profileID string) string {
	return filepath.Join(store.DataDir(), "tailscale", profileID)
}

// resolveHelperSecret reads the secret (NetBird setup key / Tailscale
// auth key) from a profile's referenced api_token credential and the
// vault. Shared by both helper kinds - the vault-state error messages
// are identical. profileName only feeds the error text. credID "" is a
// hard error (no credential assigned).
func (a *App) resolveHelperSecret(profileName, credID, secretLabel string) (string, error) {
	if credID == "" {
		return "", fmt.Errorf("profile %s: no %s credential assigned", profileName, secretLabel)
	}
	cred, err := a.db.GetCredential(credID)
	if err != nil {
		return "", fmt.Errorf("profile %s: %s credential: %w", profileName, secretLabel, err)
	}
	if cred == nil {
		return "", fmt.Errorf("profile %s: %s credential not found (was it deleted?)", profileName, secretLabel)
	}
	if cred.VaultKey == nil {
		return "", fmt.Errorf("profile %s: credential %q holds no secret in the vault - recreate it with the %s as the secret", profileName, cred.Name, secretLabel)
	}
	secret, ok, verr := a.vault.Get(*cred.VaultKey)
	if verr != nil {
		return "", fmt.Errorf("profile %s: %s: %w", profileName, secretLabel, verr)
	}
	if !ok {
		switch a.vault.Status().Kind {
		case creds.StatusLocked:
			return "", fmt.Errorf("profile %s: vault is locked - unlock it, then retry", profileName)
		case creds.StatusNotInitialized:
			return "", fmt.Errorf("profile %s: the %s was stored in a memory-only vault and lost on restart - set a master passphrase (Settings -> Vault), then recreate the credential", profileName, secretLabel)
		default:
			return "", fmt.Errorf("profile %s: %s not found in the vault - recreate the credential %q", profileName, secretLabel, cred.Name)
		}
	}
	if secret == "" {
		return "", fmt.Errorf("profile %s: %s credential holds an empty secret", profileName, secretLabel)
	}
	return secret, nil
}

// ensureTailscaleTunnel spawns (or reuses) the ssh-tool-tailscale helper
// for the profile. The auth key is resolved from the referenced
// api_token credential and passed via env; once registered, the state
// dir carries node credentials and a missing key is fine.
func (a *App) ensureTailscaleTunnel(row *store.NetworkProfile) (tunnelDialer, error) {
	if p := a.nbman.Get(row.ID); p != nil {
		a.wgTouch(row.ID)
		return p, nil
	}
	var cfg TailscaleConfig
	if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("profile %s: bad config: %w", row.Name, err)
	}
	exe, ok := pluginPath("tailscale")
	if !ok {
		return nil, fmt.Errorf("Tailscale plugin is not installed - download it in Settings -> Network profiles")
	}
	authKey := ""
	if cfg.Login != loginBrowser {
		var err error
		if authKey, err = a.resolveHelperSecret(row.Name, cfg.AuthKeyCredentialID, "auth-key"); err != nil {
			return nil, err
		}
	}
	hostname := cfg.Hostname
	if hostname == "" {
		hostname = defaultTailscaleHostname()
	}
	args := []string{"--state-dir", tailscaleStateDir(row.ID), "--hostname", hostname}
	if cfg.ControlURL != "" {
		args = append(args, "--control", cfg.ControlURL)
	}
	env := []string{"SSHTOOL_TS_AUTHKEY=" + authKey}
	opts := helperInfoOptions(a, row.ID, row.Name)
	if cfg.Login == loginBrowser {
		if err := browserLoginSupported(kindTailscale, exe); err != nil {
			return nil, err
		}
		args = append(args, "--login", loginBrowser)
		a.browserLoginOptions(row, kindTailscale, &opts)
	}
	p, err := a.nbman.EnsureWith(row.ID, row.Name, exe, args, env, opts)
	if err != nil {
		return nil, err
	}
	a.wgTouch(row.ID)
	a.recordAudit("network.tunnel.start", row.ID, map[string]string{"name": row.Name, "kind": kindTailscale})
	go a.presencePublish(row.ID, kindTailscale)
	EventsEmit("network_tunnel_changed", row.ID)
	return p, nil
}

// normalizeMgmtURL tolerates a management URL typed without a scheme
// ("vpn.example.com" -> "https://vpn.example.com"). Empty stays empty
// (means the netbird.io cloud default). An explicit http:// is left
// as-is for local/dev setups.
func normalizeMgmtURL(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return "https://" + u
	}
	return u
}

// netbirdSetupKey resolves a profile's setup key from the referenced
// api_token credential. The helper runs a pure userspace peer (no persisted
// file config), so the setup key is needed on every start; NetBird dedupes
// the device by name + state, so re-registering with a reusable key is the
// normal path.
func (a *App) netbirdSetupKey(profile, credID string) (string, error) {
	if credID == "" {
		return "", fmt.Errorf("profile %s: no setup-key credential assigned", profile)
	}
	cred, err := a.db.GetCredential(credID)
	if err != nil {
		return "", fmt.Errorf("profile %s: setup key credential: %w", profile, err)
	}
	if cred == nil {
		return "", fmt.Errorf("profile %s: setup key credential not found (was it deleted?)", profile)
	}
	if cred.VaultKey == nil {
		return "", fmt.Errorf("profile %s: credential %q holds no secret in the vault - recreate it with the setup key as the secret", profile, cred.Name)
	}
	setupKey, ok, verr := a.vault.Get(*cred.VaultKey)
	if verr != nil {
		return "", fmt.Errorf("profile %s: setup key: %w", profile, verr)
	}
	if !ok {
		switch a.vault.Status().Kind {
		case creds.StatusLocked:
			return "", fmt.Errorf("profile %s: vault is locked - unlock it, then retry", profile)
		case creds.StatusNotInitialized:
			return "", fmt.Errorf("profile %s: the setup key was stored in a memory-only vault and lost on restart - set a master passphrase (Settings -> Vault), then recreate the credential", profile)
		default:
			return "", fmt.Errorf("profile %s: setup key not found in the vault - recreate the credential %q", profile, cred.Name)
		}
	}
	if setupKey == "" {
		return "", fmt.Errorf("profile %s: setup key credential holds an empty secret", profile)
	}
	setupKey = netbirdKeyFromCommand(setupKey)
	if setupKey == "" {
		return "", fmt.Errorf("profile %s: credential %q holds a netbird command whose --setup-key has no value", profile, cred.Name)
	}
	if msg := netbirdKeyProblem(setupKey); msg != "" {
		return "", fmt.Errorf("profile %s: credential %q: %s", profile, cred.Name, msg)
	}
	return setupKey, nil
}

// ensureNetbirdTunnel spawns (or reuses) the ssh-tool-netbird helper
// for the profile. The setup key is resolved from the referenced
// api_token credential and passed via env; once registered, the state
// dir carries device credentials and a missing key is fine.
func (a *App) ensureNetbirdTunnel(row *store.NetworkProfile) (tunnelDialer, error) {
	if p := a.nbman.Get(row.ID); p != nil {
		a.wgTouch(row.ID)
		return p, nil
	}
	var cfg NetbirdConfig
	if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("profile %s: bad config: %w", row.Name, err)
	}
	exe, ok := pluginPath("netbird")
	if !ok {
		return nil, fmt.Errorf("NetBird plugin is not installed - download it in Settings -> Network profiles")
	}
	setupKey := ""
	if cfg.Login != loginBrowser {
		var err error
		if setupKey, err = a.netbirdSetupKey(row.Name, cfg.SetupKeyCredentialID); err != nil {
			return nil, err
		}
	}
	device := cfg.DeviceName
	if device == "" {
		device = defaultNetbirdDeviceName()
	}
	args := []string{"--state-dir", netbirdStateDir(row.ID), "--device", device}
	if cfg.ManagementURL != "" {
		args = append(args, "--management", cfg.ManagementURL)
	}
	env := []string{"SSHTOOL_NB_SETUP_KEY=" + setupKey}
	opts := helperInfoOptions(a, row.ID, row.Name)
	if cfg.Login == loginBrowser {
		if err := browserLoginSupported(kindNetbird, exe); err != nil {
			return nil, err
		}
		args = append(args, "--login", loginBrowser)
		if key := loadVPNIdentity(row.ID); key != "" {
			env = append(env, "SSHTOOL_NB_IDENTITY="+key)
		}
		a.browserLoginOptions(row, kindNetbird, &opts)
	}
	p, err := a.nbman.EnsureWith(row.ID, row.Name, exe, args, env, opts)
	if err != nil {
		return nil, err
	}
	a.wgTouch(row.ID)
	a.recordAudit("network.tunnel.start", row.ID, map[string]string{"name": row.Name, "kind": kindNetbird})
	go a.presencePublish(row.ID, kindNetbird)
	EventsEmit("network_tunnel_changed", row.ID)
	return p, nil
}

// wgDialerFor implements the per-profile connect policy and returns
// the dialer the SSH layer should use for the first hop:
//
//	paused      -> plain direct dial (tunnel never starts)
//	mode auto   -> direct probe first, tunnel fallback
//	mode always -> tunnel, errors surface
//
// physicalDialLocalAddr returns the physical NIC's address as a TCP LocalAddr to
// bind direct dials to, or nil when physical-NIC binding is off or no NIC is
// found (nil LocalAddr = default OS behaviour).
func (a *App) physicalDialLocalAddr() *net.TCPAddr {
	if !a.boolSetting("wg_bind_physical") {
		return nil
	}
	src, ok := wg.PhysicalSourceIP()
	if !ok {
		return nil
	}
	return &net.TCPAddr{IP: net.IP(src.AsSlice())}
}

func (a *App) wgDialerFor(profileID string) (sshlayer.ContextDialer, error) {
	return a.wgDialerForCtx(context.Background(), profileID)
}

// wgDialerForCtx is wgDialerFor for an SSH connect: hookCtx carries the
// connect's progress callback, and each step that can take a while (the
// direct probe, starting the tunnel) is reported through it, so the
// Connect button says what it waits on instead of only "Connecting".
func (a *App) wgDialerForCtx(hookCtx context.Context, profileID string) (sshlayer.ContextDialer, error) {
	row, err := a.db.GetNetworkProfile(profileID)
	if err != nil {
		return nil, err
	}
	pol := parsePolicy(row.ConfigJSON)

	// The SSH layer passes a *string under DialPathKey so the UI can
	// show which transport the session ACTUALLY used - "direct" when
	// an auto/paused policy skipped the tunnel.
	report := func(ctx context.Context, path string) {
		if h, ok := ctx.Value(sshlayer.DialPathKey{}).(*string); ok {
			*h = path
		}
	}
	// When physical-NIC binding is on, source direct dials from the physical
	// NIC too. Otherwise the auto-mode "direct" probe dials through whatever
	// owns the default route - e.g. a UniFi Identity TUN Mode split tunnel -
	// which makes a firm-routed host look "reachable directly" and wrongly
	// skips our WireGuard tunnel. Binding the probe to the real NIC makes
	// "reachable directly" mean "reachable over my own network", matching the
	// tunnel's own source-bind.
	// Only the probe is bound: a paused profile and the mobile path dial
	// as the OS routes (a system VPN included), and a bound IPv4 source
	// would also rule out IPv6 destinations.
	dialFrom := func(local *net.TCPAddr) sshlayer.ContextDialer {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			report(ctx, "direct")
			var d net.Dialer
			if local != nil {
				d.LocalAddr = local // never a typed nil in the interface
			}
			return d.DialContext(ctx, network, addr)
		}
	}
	direct := dialFrom(nil)
	probe := dialFrom(a.physicalDialLocalAddr())
	if pol.Paused {
		return direct, nil
	}
	if pol.Mode == wg.ModeAuto {
		// On mobile a plugin kind has no tunnel to fall back to: dial
		// directly (through the system VPN, if one is up) without the
		// probe timeout, and say why it failed.
		if uerr := pluginKindUnsupported(pol.Kind); uerr != nil {
			return func(ctx context.Context, network, addr string) (net.Conn, error) {
				c, err := direct(ctx, network, addr)
				if err != nil {
					return nil, fmt.Errorf("%w (%v)", uerr, err)
				}
				return c, nil
			}, nil
		}
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			// The tunnel is already up: try it first, without the direct
			// probe. Someone is working through it, so this machine is most
			// likely away from the network the host sits on, and the probe
			// would only add its timeout to every connect. When the tunnel
			// cannot reach the host (back on-site with the VPN left up),
			// the direct dial still gets its turn, with directProbeTimeout
			// kept free for it out of the connect deadline.
			// With directProbeTimeout or less left there is no room for both,
			// and the probe path below still reaches the tunnel if the
			// direct dial fails.
			dl, hasDL := ctx.Deadline()
			roomForBoth := !hasDL || time.Until(dl) > directProbeTimeout
			if roomForBoth && a.tunnelStatus(row.ID).Running {
				t, terr := a.ensureTunnelCtx(ctx, row)
				if errors.Is(terr, errProfilePaused) {
					return direct(ctx, network, addr)
				}
				if terr == nil {
					sshlayer.ReportProgress(ctx, "Connecting to "+addr+" via VPN "+row.Name+" (already up)")
					tctx, tcancel := ctx, context.CancelFunc(func() {})
					if hasDL {
						tctx, tcancel = context.WithDeadline(ctx, dl.Add(-directProbeTimeout))
					}
					c, err := t.DialContext(tctx, network, addr)
					tcancel()
					if err == nil {
						report(ctx, "tunnel")
						return c, nil
					}
					if ctx.Err() != nil {
						return nil, err
					}
					sshlayer.ReportProgress(ctx, "Not reachable via VPN "+row.Name+" - trying "+addr+" directly")
					pctx, cancel := context.WithTimeout(ctx, directProbeTimeout)
					dc, derr := probe(pctx, network, addr)
					cancel()
					if derr != nil {
						return nil, &viaTunnelError{fmt.Errorf("via tunnel %q: %w (direct dial failed too: %v)", row.Name, err, derr)}
					}
					log.Printf("net: %s not reachable via running tunnel %s, reached directly", addr, row.Name)
					return dc, nil
				}
			}
			sshlayer.ReportProgress(ctx, "Checking if "+addr+" is reachable directly")
			pctx, cancel := context.WithTimeout(ctx, directProbeTimeout)
			c, derr := probe(pctx, network, addr)
			cancel()
			if derr == nil {
				log.Printf("net: %s reachable directly, skipping tunnel %s", addr, row.Name)
				a.notePluginMissing(row, pol.Kind)
				return c, nil
			}
			a.reportTunnelStep(ctx, row, "Not reachable directly - ")
			t, terr := a.ensureTunnelCtx(ctx, row)
			if errors.Is(terr, errProfilePaused) {
				// Paused meanwhile: as the OS routes, which the probe (short,
				// maybe bound to one NIC) did not try.
				return direct(ctx, network, addr)
			}
			if terr != nil {
				return nil, fmt.Errorf("direct dial failed (%v) and tunnel failed: %w", derr, &vpnStartError{terr})
			}
			log.Printf("net: %s not reachable directly, dialing via tunnel %s", addr, row.Name)
			report(ctx, "tunnel")
			sshlayer.ReportProgress(ctx, "Connecting to "+addr+" via VPN "+row.Name)
			// The probe and the tunnel start came out of the connect
			// deadline; the dial through the fresh tunnel (a DNS lookup
			// inside it first, for a name) gets a budget of its own, or a
			// short connect timeout leaves it nothing and it fails at once.
			tctx, tcancel := withDialFloor(ctx, tunnelDialFloor)
			defer tcancel()
			c, err := t.DialContext(tctx, network, addr)
			return c, throughVPN(row.Name, err)
		}, nil
	}
	a.reportTunnelStep(hookCtx, row, "")
	t, err := a.ensureTunnelCtx(hookCtx, row)
	if errors.Is(err, errProfilePaused) {
		return direct, nil // paused while the tunnel was starting
	}
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		report(ctx, "tunnel")
		sshlayer.ReportProgress(ctx, "Connecting to "+addr+" via VPN "+row.Name)
		c, err := t.DialContext(ctx, network, addr)
		return c, throughVPN(row.Name, err)
	}, nil
}

// throughVPN marks a dial that a running VPN carried and the other side did
// not take: the VPN itself is not what to look at (connectErrors.ts reads it).
// One whose VPN is silent says so already.
func throughVPN(name string, err error) error {
	var silent *wg.SilentError
	if err == nil || errors.As(err, &silent) || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("through VPN %q: %w", name, err)
}

// reportTunnelStep says whether the connect starts the profile's tunnel
// (which can take seconds and may ask for a login) or rides one that is
// already up.
func (a *App) reportTunnelStep(ctx context.Context, row *store.NetworkProfile, prefix string) {
	if a.vpnNeedsAnswer(row.ID) {
		return // nothing starts before the answer, which says more (askVPN)
	}
	verb := "Starting"
	if a.tunnelStatus(row.ID).Running {
		verb = "Using"
	}
	if prefix != "" {
		verb = strings.ToLower(verb)
	}
	sshlayer.ReportProgress(ctx, prefix+verb+" VPN "+row.Name)
}

// wgBackgroundDialerFor is the timer-refresh variant: it NEVER starts
// a tunnel. Paused -> direct; tunnel already up (someone is working
// through it) -> use it; auto mode -> direct only, no tunnel
// fallback; otherwise inventory.ErrTunnelWaiting so the refresh is
// skipped as an expected idle state.
func (a *App) wgBackgroundDialerFor(profileID string) (sshlayer.ContextDialer, error) {
	row, err := a.db.GetNetworkProfile(profileID)
	if err != nil {
		return nil, err
	}
	pol := parsePolicy(row.ConfigJSON)

	directLocalAddr := a.physicalDialLocalAddr()
	direct := func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := net.Dialer{LocalAddr: directLocalAddr}
		return d.DialContext(ctx, network, addr)
	}
	if pol.Paused {
		return direct, nil
	}
	// Ride an already-running tunnel of either kind, but never START
	// one for a background poll.
	if t := a.wgman.Get(profileID); t != nil {
		a.wgTouch(profileID)
		return t.DialContext, nil
	}
	if p := a.nbman.Get(profileID); p != nil {
		a.wgTouch(profileID)
		return p.DialContext, nil
	}
	if pol.Mode == wg.ModeAuto {
		return direct, nil
	}
	return nil, inventory.ErrTunnelWaiting
}

// wgProbeDialerFor is the liveness-probe variant. Unlike the background dialer
// it NEVER source-binds and NEVER falls back to a plain direct dial for a
// WG-profile host: a host reachable only over the tunnel can't be reached
// directly anyway, and a direct probe from the physical NIC would just time out
// and paint a false "down". So: paused -> plain direct (the profile explicitly
// wants direct); a live tunnel -> ride it; otherwise ErrTunnelWaiting, which the
// caller maps to "unknown" (no dot) rather than down. It never starts a tunnel.
//
// By default the probe only RIDES an existing tunnel - it does not wgTouch it,
// so a tunnel left running only for liveness dots after the last SSH session
// closed still reaches its idle-stop instead of being held up by background
// probing. When liveness_probe_keep_tunnel is on, the probe touches the tunnel
// like a real dial, keeping it warm while the folder is expanded (opt-in, for
// users who want the tunnel ready for a quick reconnect).
func (a *App) wgProbeDialerFor(profileID string) (sshlayer.ContextDialer, error) {
	row, err := a.db.GetNetworkProfile(profileID)
	if err != nil {
		return nil, err
	}
	pol := parsePolicy(row.ConfigJSON)
	if pol.Paused {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}, nil
	}
	keepWarm := a.boolSetting("liveness_probe_keep_tunnel")
	if t := a.wgman.Get(profileID); t != nil {
		if keepWarm {
			a.wgTouch(profileID)
		}
		return t.DialContext, nil
	}
	if p := a.nbman.Get(profileID); p != nil {
		if keepWarm {
			a.wgTouch(profileID)
		}
		return p.DialContext, nil
	}
	return nil, inventory.ErrTunnelWaiting
}

func wgPrivateKeyVaultKey(profileID string) string {
	return "wg_private_key:" + profileID
}

func wgPSKVaultKey(profileID, peerPublicKey string) string {
	return "wg_psk:" + profileID + ":" + peerPublicKey
}

// loadWgProfile reads the stored profile and re-attaches its secrets
// from the vault. Fails when the vault is locked - same UX as a
// stored password: unlock first.
func (a *App) loadWgProfile(profileID string) (*wg.Profile, error) {
	row, err := a.db.GetNetworkProfile(profileID)
	if err != nil {
		return nil, err
	}
	var p wg.Profile
	if err := json.Unmarshal([]byte(row.ConfigJSON), &p); err != nil {
		return nil, fmt.Errorf("profile %s: bad config: %w", row.Name, err)
	}
	p.ID = row.ID
	p.Name = row.Name
	priv, ok, err := a.vault.Get(wgPrivateKeyVaultKey(row.ID))
	if err != nil {
		return nil, fmt.Errorf("profile %s: private key: %w (vault locked?)", row.Name, err)
	}
	if !ok {
		return nil, fmt.Errorf("profile %s: private key missing from vault", row.Name)
	}
	p.PrivateKey = priv
	for i := range p.Peers {
		if !p.Peers[i].HasPSK {
			continue
		}
		psk, ok, err := a.vault.Get(wgPSKVaultKey(row.ID, p.Peers[i].PublicKey))
		if err != nil {
			return nil, fmt.Errorf("profile %s: preshared key: %w", row.Name, err)
		}
		if ok {
			p.Peers[i].PresharedKey = psk
		}
	}
	return &p, nil
}

// ensureWgTunnel returns the running tunnel for the profile, starting
// it (vault secrets + userspace device) when needed. Every caller
// leaves a short wgTouch hold so tunnels whose user never registers a
// session (inventory fetch, connect that fails auth, manual test)
// still flow into the idle-stop accounting instead of running forever.
func (a *App) ensureWgTunnel(profileID string) (*wg.Tunnel, error) {
	if t := a.wgman.Get(profileID); t != nil {
		a.wgTouch(profileID)
		return t, nil
	}
	// Guard against flapping a synced WG identity: if another machine
	// owns this tunnel and the user hasn't authorised a take-over,
	// refuse with a recognisable error so the UI can offer one. The
	// error carries "<profileID>|<ownerName>" after the prefix so the
	// frontend take-over dialog has both without a resolve round-trip.
	if owner, blocked := a.presenceBlocksBringUp(profileID); blocked {
		return nil, fmt.Errorf("%s%s|%s", errProfileBusyPrefix, profileID, owner)
	}
	p, err := a.loadWgProfile(profileID)
	if err != nil {
		return nil, err
	}
	t, err := a.wgman.Ensure(p)
	if err != nil {
		return nil, err
	}
	a.wgTouch(profileID)
	a.recordAudit("network.tunnel.start", profileID, map[string]string{"name": p.Name})
	// Claim presence for this WG profile across synced machines.
	go a.presencePublish(profileID, kindWireguard)
	EventsEmit("network_tunnel_changed", profileID)
	go func() {
		if a.awaitHandshake(profileID, t, 0) {
			EventsEmit("network_tunnel_changed", profileID)
		}
	}()
	return t, nil
}

// wgWentSilent shows a running tunnel whose peer stopped answering, until the
// peer is heard again or the tunnel ends.
func (a *App) wgWentSilent(profileID string) {
	EventsEmit("network_tunnel_changed", profileID)
	t := a.wgman.Get(profileID)
	for t != nil && a.wgman.Get(profileID) == t && a.wgman.Status(profileID).Silent {
		time.Sleep(2 * time.Second)
	}
	EventsEmit("network_tunnel_changed", profileID)
}

// awaitHandshake waits until the tunnel's peer has answered, for at most
// limit (0 = as long as the tunnel lives).
func (a *App) awaitHandshake(profileID string, t *wg.Tunnel, limit time.Duration) bool {
	start := time.Now()
	for a.wgman.Get(profileID) == t {
		if a.wgman.Status(profileID).LastHandshake > 0 {
			return true
		}
		passed := time.Since(start)
		if limit > 0 && passed >= limit {
			return false
		}
		if passed < 10*time.Second {
			time.Sleep(100 * time.Millisecond)
		} else {
			time.Sleep(time.Second)
		}
	}
	return false
}

// storeWgProfile strips secrets into the vault and persists the rest.
// Used by both create and update.
func (a *App) storeWgSecrets(profileID string, p *wg.Profile) error {
	if p.PrivateKey != "" {
		if err := a.vault.Put(wgPrivateKeyVaultKey(profileID), p.PrivateKey); err != nil {
			return fmt.Errorf("store private key: %w (vault locked?)", err)
		}
	}
	for _, peer := range p.Peers {
		if peer.PresharedKey == "" {
			continue
		}
		if err := a.vault.Put(wgPSKVaultKey(profileID, peer.PublicKey), peer.PresharedKey); err != nil {
			return fmt.Errorf("store preshared key: %w", err)
		}
	}
	return nil
}

// secretlessJSON serializes the profile for the DB row. PrivateKey /
// PresharedKey have `json:"-"` on the struct, so a plain Marshal is
// already secretless; this keeps that guarantee in one named place.
func secretlessJSON(p *wg.Profile) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// NetworkProfileInfo is the list shape for the UI: the stored row plus
// the parsed secretless config for display. Kind selects which of
// Profile (WireGuard) / Netbird is populated.
type NetworkProfileInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // "wireguard" | "netbird" | "tailscale"
	Mode   string `json:"mode"`
	Paused bool   `json:"paused"`
	// IdleStopMinutes is the per-profile override: null = global
	// setting, -1 never, otherwise minutes.
	IdleStopMinutes *int             `json:"idle_stop_minutes"`
	LocalProxy      LocalProxyConfig `json:"local_proxy"`
	// OnDemand: when something needs the VPN while it is down, "" connects
	// it, "ask" asks first, "manual" leaves it down.
	OnDemand string `json:"on_demand,omitempty"`
	// LocalProxyListening: the local proxy is on and its port is bound.
	LocalProxyListening bool               `json:"local_proxy_listening"`
	Profile             wg.Profile         `json:"profile"`               // WG only
	Netbird             *NetbirdConfig     `json:"netbird,omitempty"`     // NetBird only
	Tailscale           *TailscaleConfig   `json:"tailscale,omitempty"`   // Tailscale only
	OpenConnect         *OpenConnectConfig `json:"openconnect,omitempty"` // OpenConnect only
	OpenVPN             *OpenVPNConfig     `json:"openvpn,omitempty"`     // OpenVPN only
	Checkpoint          *CheckpointConfig  `json:"checkpoint,omitempty"`  // Check Point only
	// SignIn is this machine's browser sign-in, for a profile that uses one.
	SignIn              *VPNSignIn         `json:"sign_in,omitempty"`
	Status              wg.Status          `json:"status"`
	CreatedAt           int64              `json:"created_at"`
	UpdatedAt           int64              `json:"updated_at"`
}

func (a *App) infoFor(row store.NetworkProfile) NetworkProfileInfo {
	pol := parsePolicy(row.ConfigJSON)
	info := NetworkProfileInfo{
		ID: row.ID, Name: row.Name,
		Kind: pol.Kind, Mode: pol.Mode, Paused: pol.Paused,
		IdleStopMinutes: pol.IdleStopMinutes, OnDemand: pol.OnDemand,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		Status:     a.tunnelStatus(row.ID),
		LocalProxy: profileLocalProxy(row.ConfigJSON),
	}
	localProxies.Lock()
	info.LocalProxyListening = localProxies.m[row.ID] != nil
	localProxies.Unlock()
	switch pol.Kind {
	case kindNetbird:
		var nb NetbirdConfig
		_ = json.Unmarshal([]byte(row.ConfigJSON), &nb)
		info.Netbird = &nb
		info.SignIn = vpnSignInFor(row.ID, pol.Kind, nb.Login)
	case kindTailscale:
		var ts TailscaleConfig
		_ = json.Unmarshal([]byte(row.ConfigJSON), &ts)
		info.Tailscale = &ts
		info.SignIn = vpnSignInFor(row.ID, pol.Kind, ts.Login)
	case kindOpenConnect:
		var oc OpenConnectConfig
		_ = json.Unmarshal([]byte(row.ConfigJSON), &oc)
		info.OpenConnect = &oc
	case kindOpenVPN:
		var ov OpenVPNConfig
		_ = json.Unmarshal([]byte(row.ConfigJSON), &ov)
		info.OpenVPN = &ov
	case kindCheckpoint:
		var cp CheckpointConfig
		_ = json.Unmarshal([]byte(row.ConfigJSON), &cp)
		info.Checkpoint = &cp
	default:
		_ = json.Unmarshal([]byte(row.ConfigJSON), &info.Profile)
		info.Profile.ID = row.ID
		info.Profile.Name = row.Name
	}
	return info
}

// NetworkProfilesList returns every stored profile with live status.
func (a *App) NetworkProfilesList() ([]NetworkProfileInfo, error) {
	rows, err := a.db.ListNetworkProfiles()
	if err != nil {
		return nil, err
	}
	out := make([]NetworkProfileInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, a.infoFor(r))
	}
	return out, nil
}

// NetworkProfileCreate parses a wg-quick conf, stores its secrets in
// the vault and the rest in the DB.
func (a *App) NetworkProfileCreate(name, confText string) (*NetworkProfileInfo, error) {
	p, err := wg.ParseConf(confText)
	if err != nil {
		return nil, err
	}
	if p.PrivateKey == "" || p.PrivateKey == wg.KeepSecret {
		return nil, fmt.Errorf("config has no PrivateKey")
	}
	cfg, err := secretlessJSON(p)
	if err != nil {
		return nil, err
	}
	defer creds.EditPair()()
	row, err := a.db.CreateNetworkProfile(name, cfg)
	if err != nil {
		return nil, err
	}
	if err := a.storeWgSecrets(row.ID, p); err != nil {
		// Don't keep a profile whose secrets never made it to the vault.
		_ = a.db.DeleteNetworkProfile(row.ID)
		return nil, err
	}
	a.recordAudit("network.profile.create", row.ID, map[string]string{"name": name})
	info := a.infoFor(*row)
	return &info, nil
}

// NetworkProfileCreateNetbird stores a NetBird profile: management
// URL, device name and a reference to the api_token credential that
// holds the setup key. Nothing secret lives on the row. Requires the
// NetBird plugin so the config can't be created and then fail to run
// with no explanation.
// defaultNetbirdDeviceName derives a NetBird peer name from this
// machine's hostname plus a ".ssh-tool" suffix, so a peer registered by
// this app is recognisable in the NetBird dashboard and distinct per
// machine. Sanitised to the character set NetBird accepts for a device
// name (alphanumerics, hyphen, dot): whitespace and anything else
// collapses to a hyphen. Falls back to a bare "ssh-tool" if the
// hostname is empty or sanitises to nothing.
func defaultNetbirdDeviceName() string {
	return netbirdDeviceNameFrom(machineName())
}

func netbirdDeviceNameFrom(host string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(host) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	base := strings.Trim(b.String(), "-.")
	if base == "" {
		return "ssh-tool"
	}
	return base + ".ssh-tool"
}

// SuggestNetbirdDeviceName is the default the create form pre-fills:
// "<hostname>.ssh-tool". The user can still edit it before saving.
func (a *App) SuggestNetbirdDeviceName() string {
	return defaultNetbirdDeviceName()
}

// defaultTailscaleHostname derives a tailnet node name from this
// machine's hostname. Sanitised to the Tailscale host label charset
// (alphanumerics + hyphen only, max 63; NO dot - Tailscale reserves it
// for the MagicDNS FQDN and would rewrite it to a hyphen anyway). No
// ".ssh-tool" suffix for the same reason. Falls back to "ssh-tool".
func defaultTailscaleHostname() string {
	return tailscaleHostnameFrom(machineName())
}

func tailscaleHostnameFrom(host string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(host) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		return "ssh-tool"
	}
	if len(base) > 63 {
		base = strings.Trim(base[:63], "-")
	}
	return base
}

// SuggestTailscaleHostname is the default the create form pre-fills.
func (a *App) SuggestTailscaleHostname() string {
	return defaultTailscaleHostname()
}

func (a *App) NetworkProfileCreateNetbird(name, managementURL, deviceName, setupKeyCredentialID, login string) (*NetworkProfileInfo, error) {
	if _, ok := pluginPath("netbird"); !ok {
		return nil, fmt.Errorf("NetBird plugin is not installed - download it first")
	}
	if err := checkVPNLogin(login); err != nil {
		return nil, err
	}
	if login == loginBrowser {
		setupKeyCredentialID = ""
	} else if setupKeyCredentialID == "" {
		return nil, fmt.Errorf("a setup-key credential is required")
	}
	cfg := NetbirdConfig{
		Kind:                 kindNetbird,
		ManagementURL:        normalizeMgmtURL(managementURL),
		DeviceName:           deviceName,
		SetupKeyCredentialID: setupKeyCredentialID,
		Login:                login,
		Mode:                 wg.ModeAlways,
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	row, err := a.db.CreateNetworkProfile(name, string(b))
	if err != nil {
		return nil, err
	}
	a.recordAudit("network.profile.create", row.ID, map[string]string{"name": name, "kind": kindNetbird})
	info := a.infoFor(*row)
	return &info, nil
}

// NetworkProfileUpdateNetbird edits a NetBird profile's fields,
// preserving its policy (mode/paused). Restarts the helper so the new
// config takes effect.
func (a *App) NetworkProfileUpdateNetbird(id, name, managementURL, deviceName, setupKeyCredentialID, login string) (*NetworkProfileInfo, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	var cfg NetbirdConfig
	if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("bad config: %w", err)
	}
	cfg.Kind = kindNetbird
	oldServer := cfg.ManagementURL
	cfg.ManagementURL = normalizeMgmtURL(managementURL)
	cfg.DeviceName = deviceName
	if err := checkVPNLogin(login); err != nil {
		return nil, err
	}
	cfg.Login = login
	switch {
	case login == loginBrowser:
		cfg.SetupKeyCredentialID = "" // not used any more: the key can be deleted
	case setupKeyCredentialID != "":
		cfg.SetupKeyCredentialID = setupKeyCredentialID
	case cfg.SetupKeyCredentialID == "":
		return nil, fmt.Errorf("a setup-key credential is required")
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	updated, err := a.saveProfileForm(id, name, string(b))
	if err != nil {
		return nil, err
	}
	a.tunnelStop(id)
	if cfg.ManagementURL != oldServer {
		forgetSignInState(kindNetbird, id) // that was another server's sign-in
	}
	a.recordAudit("network.profile.update", id, map[string]string{"name": name, "kind": kindNetbird})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// NetworkProfileCreateTailscale stores a Tailscale profile: control URL
// (blank for Tailscale's own), hostname, and a reference to the
// api_token credential that holds the auth key. Nothing secret lives on
// the row. Requires the Tailscale plugin so the config can't be created
// and then fail to run with no explanation.
func (a *App) NetworkProfileCreateTailscale(name, controlURL, hostname, authKeyCredentialID, login string) (*NetworkProfileInfo, error) {
	if _, ok := pluginPath("tailscale"); !ok {
		return nil, fmt.Errorf("Tailscale plugin is not installed - download it first")
	}
	if err := checkVPNLogin(login); err != nil {
		return nil, err
	}
	if login == loginBrowser {
		authKeyCredentialID = ""
	} else if authKeyCredentialID == "" {
		return nil, fmt.Errorf("an auth-key credential is required")
	}
	cfg := TailscaleConfig{
		Kind:                kindTailscale,
		ControlURL:          normalizeMgmtURL(controlURL),
		Hostname:            hostname,
		AuthKeyCredentialID: authKeyCredentialID,
		Login:               login,
		Mode:                wg.ModeAlways,
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	row, err := a.db.CreateNetworkProfile(name, string(b))
	if err != nil {
		return nil, err
	}
	a.recordAudit("network.profile.create", row.ID, map[string]string{"name": name, "kind": kindTailscale})
	info := a.infoFor(*row)
	return &info, nil
}

// NetworkProfileUpdateTailscale edits a Tailscale profile's fields,
// preserving its policy (mode/paused). Restarts the helper so the new
// config takes effect.
func (a *App) NetworkProfileUpdateTailscale(id, name, controlURL, hostname, authKeyCredentialID, login string) (*NetworkProfileInfo, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	var cfg TailscaleConfig
	if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("bad config: %w", err)
	}
	cfg.Kind = kindTailscale
	oldServer := cfg.ControlURL
	cfg.ControlURL = normalizeMgmtURL(controlURL)
	cfg.Hostname = hostname
	if err := checkVPNLogin(login); err != nil {
		return nil, err
	}
	cfg.Login = login
	switch {
	case login == loginBrowser:
		cfg.AuthKeyCredentialID = "" // not used any more: the key can be deleted
	case authKeyCredentialID != "":
		cfg.AuthKeyCredentialID = authKeyCredentialID
	case cfg.AuthKeyCredentialID == "":
		return nil, fmt.Errorf("an auth-key credential is required")
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	updated, err := a.saveProfileForm(id, name, string(b))
	if err != nil {
		return nil, err
	}
	a.tunnelStop(id)
	if cfg.ControlURL != oldServer {
		forgetSignInState(kindTailscale, id) // that was another server's sign-in
	}
	a.recordAudit("network.profile.update", id, map[string]string{"name": name, "kind": kindTailscale})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// NetworkProfileUpdate renames a profile and, when confText is
// non-empty, replaces its whole configuration (and vault secrets).
// A running tunnel is stopped so the next connect uses the new config.
func (a *App) NetworkProfileUpdate(id, name, confText string) (*NetworkProfileInfo, error) {
	pairDone := creds.EditPair()
	defer pairDone()
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	cfg := row.ConfigJSON
	if confText != "" {
		p, err := wg.ParseConf(confText)
		if err != nil {
			return nil, err
		}
		if p.PrivateKey == "" {
			return nil, fmt.Errorf("config has no PrivateKey")
		}
		// The edit UI renders vault-held secrets as the KeepSecret
		// placeholder - translate that back to "leave the stored
		// value alone" (storeWgSecrets skips empties).
		if p.PrivateKey == wg.KeepSecret {
			p.PrivateKey = ""
		}
		for i := range p.Peers {
			if p.Peers[i].PresharedKey == wg.KeepSecret {
				p.Peers[i].PresharedKey = ""
				p.Peers[i].HasPSK = true
			}
		}
		// The conf text carries no policy fields - keep the ones the
		// user already set on this profile.
		var old wg.Profile
		_ = json.Unmarshal([]byte(row.ConfigJSON), &old)
		p.Mode = old.Mode
		p.Paused = old.Paused
		if cfg, err = secretlessJSON(p); err != nil {
			return nil, err
		}
		if err := a.storeWgSecrets(id, p); err != nil {
			return nil, err
		}
	}
	updated, err := a.saveProfileForm(id, name, cfg)
	if err != nil {
		return nil, err
	}
	pairDone()
	a.tunnelStop(id)
	// Its networks and DNS domains changed: the app proxy reads them anew
	// instead of from its cache.
	sharedRoutesInvalidate()
	a.recordAudit("network.profile.update", id, map[string]string{"name": name, "config_replaced": fmt.Sprintf("%t", confText != "")})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// NetworkProfileRenderConf renders the stored profile back to
// wg-quick text for the edit form. Secrets come out as the
// wg.KeepSecret placeholder; NetworkProfileUpdate translates that
// back to "keep the vault value".
func (a *App) NetworkProfileRenderConf(id string) (string, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return "", err
	}
	var p wg.Profile
	if err := json.Unmarshal([]byte(row.ConfigJSON), &p); err != nil {
		return "", fmt.Errorf("bad config: %w", err)
	}
	return p.RenderConf(), nil
}

// NetworkProfileDelete stops the tunnel and removes the row + vault
// secrets; connections and folders set to it fall back to their
// inherited network (store.DeleteNetworkProfile). An OpenVPN profile's
// certificate credential stays: it is an ordinary credential now.
func (a *App) NetworkProfileDelete(id string) error {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return err
	}
	a.tunnelStop(id)
	stopLocalProxy(id)
	// Also when a secret below cannot be removed and the profile stays.
	defer EventsEmit("network_tunnel_changed", id)
	defer creds.EditPair()()
	if err := a.vault.Delete(localProxyVaultKey(id)); err != nil {
		return err
	}
	sharedRoutesInvalidate()
	// WG secrets live in the vault keyed by profile; NetBird/Tailscale
	// keep their registration state on disk. Clean up whichever this
	// profile has.
	switch parsePolicy(row.ConfigJSON).Kind {
	case kindNetbird, kindTailscale:
		a.forgetVPNMachine(row)
	case kindOpenVPN:
		if err := a.vault.Delete(ovpnStaticKeyVaultKey(id)); err != nil {
			return err
		}
	default:
		var p wg.Profile
		_ = json.Unmarshal([]byte(row.ConfigJSON), &p)
		if err := a.vault.Delete(wgPrivateKeyVaultKey(id)); err != nil {
			return err
		}
		for _, peer := range p.Peers {
			if peer.HasPSK {
				if err := a.vault.Delete(wgPSKVaultKey(id, peer.PublicKey)); err != nil {
					return err
				}
			}
		}
	}
	if err := a.db.DeleteNetworkProfile(id); err != nil {
		return err
	}
	closeBrowserProxy(id)
	a.recordAudit("network.profile.delete", id, map[string]string{"name": row.Name})
	// A network slot bound to it falls back to its unbound marker.
	go a.rematerialiseCatalogs()
	return nil
}

// NetworkProfileStop tears down a running tunnel (connections dialed
// through it drop, like killing a session).
func (a *App) NetworkProfileStop(id string) {
	holdStopped(id) // first: a tab's reconnect may be under way
	a.tunnelStop(id)
	closeBrowserProxy(id)
	EventsEmit("network_tunnel_changed", id)
}

// NetworkProfileSetPolicy updates the connect policy: mode is
// "always" or "auto"; paused is the per-profile kill switch (dial
// direct, don't start the tunnel). Pausing also stops a running
// tunnel so the switch takes effect immediately.
func (a *App) NetworkProfileSetPolicy(id, mode string, paused bool) (*NetworkProfileInfo, error) {
	if mode != wg.ModeAlways && mode != wg.ModeAuto {
		return nil, fmt.Errorf("mode must be %q or %q", wg.ModeAlways, wg.ModeAuto)
	}
	// Only mode and paused: decoding into a typed profile and writing that back
	// would drop its kind and every field the type does not know.
	updated, err := a.editProfileConfig(id, func(m map[string]json.RawMessage) bool {
		m["mode"], _ = json.Marshal(mode)
		m["paused"], _ = json.Marshal(paused)
		return true
	})
	if err != nil {
		return nil, err
	}
	if paused {
		a.tunnelStop(id)
		closeBrowserProxy(id)
	}
	a.recordAudit("network.profile.policy", id, map[string]string{"mode": mode, "paused": fmt.Sprintf("%t", paused)})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// NetworkProfileSetIdleStop sets how many minutes the profile's tunnel
// stays up after its last SSH session closes (0 = at once, -1 = never);
// nil drops the override so the global setting applies. An idle running
// tunnel is re-armed with the new value at once.
func (a *App) NetworkProfileSetIdleStop(id string, minutes *int) (*NetworkProfileInfo, error) {
	if minutes != nil && *minutes < idleStopNever {
		return nil, fmt.Errorf("minutes must be -1 (never) or more")
	}
	updated, err := a.editProfileConfig(id, func(m map[string]json.RawMessage) bool {
		if minutes == nil {
			delete(m, "idle_stop_minutes")
		} else {
			m["idle_stop_minutes"], _ = json.Marshal(*minutes)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	a.rearmIdleStop(id)
	val := "global"
	if minutes != nil {
		val = strconv.Itoa(*minutes)
	}
	a.recordAudit("network.profile.idle_stop", id, map[string]string{"minutes": val})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// ----- Tunnel lifecycle: stop when the last session using it closes -----

// wgLinger is how long an idle tunnel stays up after its last SSH
// session closes. Long enough to cover a quick disconnect/reconnect
// cycle without paying the tunnel setup again; short enough that the
// network path doesn't sit open all day unused.
const wgLinger = 2 * time.Minute

// wgTouch places a short-lived hold on a profile's tunnel: an
// anonymous acquire that self-releases after 30s. Every tunnel dial
// that has no session lifecycle of its own (inventory fetch, failed
// SSH attempt, manual test) goes through this, so such tunnels still
// reach wgRelease's idle-stop path instead of staying up forever.
func (a *App) wgTouch(profileID string) {
	key := fmt.Sprintf("touch:%s:%d", profileID, time.Now().UnixNano())
	a.wgAcquire(profileID, key)
	time.AfterFunc(30*time.Second, func() { a.wgRelease(key) })
}

// wgAcquireFor is wgAcquire for a hold that is not a tab or a tunnel: what
// names it for the user (NetworkProfileUsers).
func (a *App) wgAcquireFor(profileID, key, what string) {
	a.wgAcquire(profileID, key)
	a.wgDescribe(key, what)
}

// wgHoldBatch holds the VPNs the hosts of a run go through until it is over;
// what names the run. In Auto mode some of them may be reached directly.
func (a *App) wgHoldBatch(hosts []sshlayer.BatchHostInput, what string) (release func()) {
	names := map[string][]string{}
	for _, h := range hosts {
		if h.Session == nil && h.Refused == "" && h.Settings != nil && h.Settings.NetworkProfileID != nil {
			names[*h.Settings.NetworkProfileID] = append(names[*h.Settings.NetworkProfileID], h.Name)
		}
	}
	var holds []string
	for pid, on := range names {
		label := on[0]
		if len(on) > 1 {
			label = fmt.Sprintf("%d servers", len(on))
		}
		key := "batch:" + uuid.NewString()
		a.wgAcquireFor(pid, key, what+" on "+label)
		holds = append(holds, key)
	}
	return func() {
		for _, k := range holds {
			a.wgRelease(k)
		}
	}
}

func (a *App) wgDescribe(key, what string) {
	a.wgSessMu.Lock()
	defer a.wgSessMu.Unlock()
	if _, held := a.wgSessProfile[key]; !held {
		return
	}
	if a.wgSessWhat == nil {
		a.wgSessWhat = map[string]string{}
	}
	a.wgSessWhat[key] = what
}

// NetworkProfileUsers names what goes through the profile's tunnel right now,
// terminals of one server together with a count: what a Disconnect cuts.
func (a *App) NetworkProfileUsers(id string) []string {
	a.wgSessMu.Lock()
	what := map[string]string{}
	for key, pid := range a.wgSessProfile {
		if pid == id {
			what[key] = a.wgSessWhat[key]
		}
	}
	a.wgSessMu.Unlock()
	count := map[string]int{}
	a.metaMu.Lock()
	for key, w := range what {
		if m, ok := a.sessionMeta[key]; ok && m.tunnel {
			count[m.name+" (tunnels)"] = 1
		} else if ok {
			count[m.name+" (terminal)"]++
		} else if w != "" { // else a dial or a check that is over in a moment
			count[w] = 1 // one tab can hold several
		}
	}
	a.metaMu.Unlock()
	if browserOpen(id) {
		count["its browser"] = 1
	}
	out := make([]string, 0, len(count))
	for w, n := range count {
		if n > 1 {
			w = fmt.Sprintf("%s x%d", w, n)
		}
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// wgAcquire marks a session as using a profile's tunnel and cancels
// any pending idle stop.
func (a *App) wgAcquire(profileID, sessionID string) {
	a.wgSessMu.Lock()
	defer a.wgSessMu.Unlock()
	if a.wgSessProfile == nil {
		a.wgSessProfile = map[string]string{}
	}
	a.wgSessProfile[sessionID] = profileID
	if t := a.wgStopTimers[profileID]; t != nil {
		t.Stop()
		delete(a.wgStopTimers, profileID)
	}
}

// wgRelease drops a session's claim; when it was the profile's last
// one, schedule the idle stop. Safe to call for sessions that never
// used a tunnel (no-op).
func (a *App) wgRelease(sessionID string) {
	a.wgSessMu.Lock()
	defer a.wgSessMu.Unlock()
	pid, ok := a.wgSessProfile[sessionID]
	if !ok {
		return
	}
	delete(a.wgSessProfile, sessionID)
	delete(a.wgSessWhat, sessionID)
	if a.profileInUseLocked(pid) {
		return
	}
	a.scheduleIdleStopLocked(pid)
}

// rearmIdleStop restarts the idle-stop countdown of running tunnels no
// session holds, so a changed idle stop (per profile, or the global
// one when id is "") takes effect without waiting for a reconnect.
func (a *App) rearmIdleStop(id string) {
	rows, err := a.db.ListNetworkProfiles()
	if err != nil {
		return
	}
	a.wgSessMu.Lock()
	defer a.wgSessMu.Unlock()
	for _, r := range rows {
		if (id != "" && r.ID != id) || !a.tunnelStatus(r.ID).Running || a.profileInUseLocked(r.ID) {
			continue
		}
		a.scheduleIdleStopLocked(r.ID)
	}
}

// profileInUseLocked reports whether any session still holds the
// profile's tunnel. Caller holds wgSessMu.
func (a *App) profileInUseLocked(pid string) bool {
	for _, p := range a.wgSessProfile {
		if p == pid {
			return true
		}
	}
	return false
}

// scheduleIdleStopLocked (re)arms the profile's idle stop with its own
// idle_stop_minutes. Caller holds wgSessMu.
func (a *App) scheduleIdleStopLocked(pid string) {
	if a.wgStopTimers == nil {
		a.wgStopTimers = map[string]*time.Timer{}
	}
	if t := a.wgStopTimers[pid]; t != nil {
		t.Stop()
		delete(a.wgStopTimers, pid)
	}
	linger, stop := wgLinger, true
	if row, err := a.db.GetNetworkProfile(pid); err == nil {
		linger, stop = a.idleStopFor(parsePolicy(row.ConfigJSON))
	}
	if !stop {
		return // the profile keeps its tunnel up until stopped by hand
	}
	a.wgStopTimers[pid] = time.AfterFunc(linger, func() {
		a.wgSessMu.Lock()
		delete(a.wgStopTimers, pid)
		if a.profileInUseLocked(pid) {
			a.wgSessMu.Unlock()
			return // reacquired while lingering
		}
		a.wgSessMu.Unlock()
		// Named from the profile row, not the WireGuard manager: the idle
		// stop covers every kind, and only WG tunnels live in wgman.
		name, kind := pid, kindWireguard
		if row, err := a.db.GetNetworkProfile(pid); err == nil {
			name, kind = row.Name, parsePolicy(row.ConfigJSON).Kind
		}
		log.Printf("network: %s tunnel %q idle for %s, stopping", kind, name, linger)
		a.idleStopTunnel(pid, kind)
		EventsEmit("network_tunnel_changed", pid)
	})
}

// wgTrackSession wires the indicator + lifecycle for a freshly
// connected session: returns the profile display name when the
// session dialed through a tunnel (and registers it for idle-stop
// accounting), "" otherwise.
func (a *App) wgTrackSession(sess *sshlayer.Session, settings *store.ResolvedSettings) string {
	if settings.NetworkProfileID == nil || sess.NetworkVia != "tunnel" {
		return ""
	}
	pid := *settings.NetworkProfileID
	a.wgAcquire(pid, sess.ID)
	if sess.Ended() { // its close hook ran before there was a hold to release
		a.wgRelease(sess.ID)
	}
	if row, err := a.db.GetNetworkProfile(pid); err == nil {
		return row.Name
	}
	return pid
}

// wgHoldFor is wgTrackSession for a session whose close hook releases it. One
// that has ended meanwhile ran its hook before there was a hold to release.
// what names the hold (wgAcquireFor).
func (a *App) wgHoldFor(sess *sshlayer.Session, settings *store.ResolvedSettings, what string) {
	a.wgTrackSession(sess, settings)
	a.wgDescribe(sess.ID, what)
	if sess.Ended() {
		a.wgRelease(sess.ID)
	}
}

// stopTunnelsOnQuit tears down every running tunnel on app exit. WG
// devices die with the process anyway, but the NetBird helper
// processes are separate: closing them cleanly lets the peer
// deregister and avoids orphaned children. Best-effort, bounded by
// each manager's own stop timeouts.
// presenceQuitWait caps how long quit waits to release presence.
const presenceQuitWait = 2 * time.Second

// quitSteps runs the work done on the way out, logging how long each
// step took so a slow quit can be traced to the step that holds it.
func (a *App) quitSteps() {
	// ShouldQuit is asked again for every quit attempt Wails makes while
	// shutting down; the teardown runs once (a second pass logged audit
	// writes against the already closed store).
	if !a.quitDone.CompareAndSwap(false, true) {
		return
	}
	// An app started from here on waits for this one to end, rather than hand
	// over to a window that is about to go.
	if a.markQuitting != nil {
		a.markQuitting()
	}
	start := time.Now()
	quitTimed("sync flush", a.syncFlushOnQuit)
	quitTimed("tunnels", a.stopTunnelsOnQuit)
	quitTimed("sessions + store", a.closeSessionsOnQuit)
	log.Printf("quit: steps done in %s", time.Since(start).Round(time.Millisecond))
}

func quitTimed(step string, fn func()) {
	t := time.Now()
	fn()
	if d := time.Since(t); d >= 50*time.Millisecond {
		log.Printf("quit: %s took %s", step, d.Round(time.Millisecond))
	}
}

func (a *App) stopTunnelsOnQuit() {
	// Release presence for every owned profile first, so another
	// machine sees them free promptly instead of waiting for the
	// records to go stale.
	a.presence.mu.Lock()
	owned := make([]string, 0, len(a.presence.owned))
	for pid := range a.presence.owned {
		owned = append(owned, pid)
	}
	a.presence.mu.Unlock()
	quitTimed("presence poll", a.stopPresencePoll)
	if len(owned) > 0 {
		// A courtesy, not a requirement: records nobody refreshes go
		// stale after presence.StaleAfter anyway. It is a round trip to
		// the sync storage (took 11 s on a slow one, which was the whole
		// quit), so give it presenceQuitWait and leave it to staleness
		// beyond that.
		quitTimed("presence release", func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				self := a.machineID()
				a.presenceLoadSave(func(f *presence.File) {
					for _, pid := range owned {
						f.ClearOwner(pid, self)
					}
				})
			}()
			select {
			case <-done:
			case <-time.After(presenceQuitWait):
				log.Printf("quit: presence release still running after %s, leaving it to go stale", presenceQuitWait)
			}
		})
	}
	quitTimed("local proxies", stopLocalProxies)
	quitTimed("browser proxies", stopBrowserProxies)

	// Shared bastions first: a prefix may itself ride a WG tunnel, so
	// close the prefixes before tearing the tunnels down.
	if a.jumpPool != nil {
		quitTimed("shared bastions", a.jumpPool.stopAll)
	}
	if a.wgman != nil {
		quitTimed("wireguard tunnels", a.wgman.StopAll)
	}
	if a.nbman != nil {
		quitTimed("plugin tunnels", a.nbman.StopAll)
	}
}

// NetworkProfileTest brings the tunnel up and reports its status - a
// cheap "does this config load / can we register" check, for either
// kind. It does not verify a WG peer answers (WireGuard is silent
// until traffic flows); for NetBird a successful helper start already
// means registration + management sync worked.
func (a *App) NetworkProfileTest(id string) (*wg.Status, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	if _, err := a.ensureTunnel(row); err != nil {
		return nil, err
	}
	if t := a.wgman.Get(id); t != nil {
		// A device that is up says nothing about the other side.
		a.awaitHandshake(id, t, 4*time.Second)
	}
	st := a.tunnelStatus(id)
	return &st, nil
}

// withMTUAdvice adds what to change to a handshake that stalled the way an
// MTU problem does (see sshlayer.HandshakeStallError): the MTU field of the
// network profile the first hop went through, when that kind has one, or
// where else to look.
func (a *App) withMTUAdvice(err error, s *store.ResolvedSettings) error {
	var se *sshlayer.HandshakeStallError
	if !errors.As(err, &se) {
		return err
	}
	advice := "If the host is reached over a VPN, lower that VPN's MTU (e.g. 1280); otherwise a firewall that drops ICMP \"fragmentation needed\" on the way is the usual cause."
	switch {
	case !se.FirstHop:
		advice = "It stalled behind the jump host, so the MTU problem is on the jump host's network to the target, not on this machine."
	case se.Via == "tunnel" && s.NetworkProfileID != nil:
		if row, rerr := a.db.GetNetworkProfile(*s.NetworkProfileID); rerr == nil && row != nil {
			switch parsePolicy(row.ConfigJSON).Kind {
			case kindWireguard:
				advice = fmt.Sprintf("Lower the MTU of network profile %q (MTU = 1280 in its WireGuard config), then restart the tunnel.", row.Name)
			case kindOpenConnect:
				advice = fmt.Sprintf("Set a lower MTU on network profile %q (e.g. 1280), then restart the tunnel.", row.Name)
			default:
				advice = fmt.Sprintf("The path runs through network profile %q, whose MTU the VPN server sets: ask its admin for a lower one, or check the network in between.", row.Name)
			}
		}
	}
	return fmt.Errorf("%w. %s", err, advice)
}
