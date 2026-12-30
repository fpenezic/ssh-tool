package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Manager coordinates dynamic-folder refreshes: per-folder timer
// goroutines that periodically call the provider and replace the
// cached entries. Mutations go through the same flow so a manual
// refresh button and the timer share one code path.
//
// Lifecycle: caller (App) constructs once at startup, calls Start()
// to spin up timers for every existing dynamic folder, and Refresh(id)
// on demand. OnRefresh callback fires after every successful refresh
// so the frontend can re-render the tree without polling.
type Manager struct {
	db        *store.DB
	vault     *creds.Vault
	providers map[string]Provider
	onRefresh func(folderID string)

	mu      sync.Mutex
	cancels map[string]context.CancelFunc // folderID -> ctx cancel for its timer
	every   map[string]int64              // folderID -> the interval that timer runs on

	restartMu sync.Mutex // see Restart

	// refreshing serializes Refresh per folder: two overlapping refreshes
	// (timer, manual, a NetBird peer-list event) could otherwise write an
	// older fetch after a newer one.
	// A buffered channel of one per folder: unlike a mutex, waiting for
	// it can end with the caller's context.
	refreshing map[string]chan struct{}
}

func NewManager(db *store.DB, vault *creds.Vault, onRefresh func(folderID string)) *Manager {
	return &Manager{
		db:        db,
		vault:     vault,
		providers: defaultProviders(),
		onRefresh: onRefresh,
		cancels:   map[string]context.CancelFunc{},
		every:     map[string]int64{},

		refreshing: map[string]chan struct{}{},
	}
}

func defaultProviders() map[string]Provider {
	return map[string]Provider{
		Proxmox{}.Name():      Proxmox{},
		Hetzner{}.Name():      Hetzner{},
		DigitalOcean{}.Name(): DigitalOcean{},
		Linode{}.Name():       Linode{},
		Vultr{}.Name():        Vultr{},
		Scaleway{}.Name():     Scaleway{},
		AWSEC2{}.Name():       AWSEC2{},
		Ansible{}.Name():      Ansible{},
		SSHConfig{}.Name():    SSHConfig{},
		NetBird{}.Name():      NetBird{},
	}
}

// Start spawns the timer goroutine for every existing dynamic folder.
// Call once after the DB is open and migrations have run. Safe to
// call multiple times; existing timers get cancelled and respawned.
func (m *Manager) Start() {
	folders, err := m.db.ListDynamicFolders()
	if err != nil {
		log.Printf("inventory: ListDynamicFolders: %v", err)
		return
	}
	for _, f := range folders {
		m.startTimer(f)
	}
}

// ErrVaultLocked means the provider's API token is in a vault that is not
// unlocked yet.
var ErrVaultLocked = errors.New("vault locked - unlock it to refresh")

// VaultUnlocked refreshes every dynamic folder in the background. Call it
// after the vault opens: timer ticks that ran while it was locked skipped
// token-backed folders, and the next tick can be many minutes away.
func (m *Manager) VaultUnlocked() {
	folders, err := m.db.ListDynamicFolders()
	if err != nil {
		log.Printf("inventory: ListDynamicFolders: %v", err)
		return
	}
	for _, f := range folders {
		if id, _ := f.Config["api_token_credential_id"].(string); id == "" {
			continue // no token, the timer never waited on the vault
		}
		go func(folderID string) {
			if err := m.Refresh(context.Background(), folderID, false); err != nil {
				log.Printf("inventory: refresh after unlock %s: %v", folderID, err)
			}
		}(f.FolderID)
	}
}

func (m *Manager) startTimer(f store.DynamicFolder) {
	m.mu.Lock()
	if cancel, ok := m.cancels[f.FolderID]; ok {
		cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancels[f.FolderID] = cancel
	m.every[f.FolderID] = int64(f.RefreshSeconds)
	m.mu.Unlock()

	if f.RefreshSeconds <= 0 {
		return // 0 disables the timer; user can still hit manual refresh
	}
	go m.runTimer(ctx, f.FolderID, time.Duration(f.RefreshSeconds)*time.Second)
}

// failedRetryFirst is the first retry after a failed refresh; it doubles
// on every further failure up to the folder's interval. A host-based VPN
// (one the app does not run) coming up is invisible to the app, so
// waiting the full interval left the folder's error mark standing for
// minutes after the API had become reachable.
const failedRetryFirst = 15 * time.Second

func (m *Manager) runTimer(ctx context.Context, folderID string, interval time.Duration) {
	// First tick after a short delay so the boot wave doesn't all
	// hit proxmox at once.
	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	retry := failedRetryFirst
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := m.Refresh(ctx, folderID, false); err != nil {
				log.Printf("inventory: refresh %s: %v", folderID, err)
				t.Reset(nextRetry(retry, interval))
				if retry < interval {
					retry *= 2 // stops growing at the interval, no overflow
				}
				continue
			}
			retry = failedRetryFirst
			t.Reset(interval)
		}
	}
}

// nextRetry caps a failed-refresh retry delay at the regular interval.
func nextRetry(retry, interval time.Duration) time.Duration {
	if retry > interval {
		return interval
	}
	return retry
}

// Refresh runs the provider fetch + filter pipeline once and writes
// the result to the cache. Errors are recorded on the dynamic_folders
// row but don't clear the existing entries - last good state stays
// visible during transient outages.
//
// force=true (user-initiated refresh, config change) always writes
// the fetched result so the cached Raw JSON is current for the
// detail pane. The TIMER passes force=false: providers embed
// volatile metrics in Raw (Proxmox uptime/cpu/mem change every
// poll), and writing an unchanged-in-substance entry set every
// cycle kept the sync profile permanently dirty.
func (m *Manager) Refresh(ctx context.Context, folderID string, force bool) error {
	m.mu.Lock()
	gate := m.refreshing[folderID]
	if gate == nil {
		gate = make(chan struct{}, 1)
		m.refreshing[folderID] = gate
	}
	m.mu.Unlock()
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err() // e.g. a timer stopped while another refresh ran
	}
	defer func() { <-gate }()
	if err := ctx.Err(); err != nil {
		return err
	}

	// The configuration this refresh fetches for: what it prunes and
	// writes is checked against it, so a sync pull (or an edit) that
	// changes the folder's provider meanwhile does not get the old
	// provider's list, nor lose the hosts' sessions, forwards and links
	// to it.
	f, stamp, err := m.db.GetDynamicFolderStamped(folderID)
	if err != nil {
		return err
	}
	if f == nil {
		return fmt.Errorf("dynamic folder %s not found", folderID)
	}
	// setError suppresses no-op writes: a provider that's down keeps
	// failing with the SAME error every cycle, and rewriting it each
	// time dirties store.db - which the auto-sync mtime signal reads
	// as "profile changed" and pushes a snapshot of nothing.
	setError := func(msg string) {
		if f.LastError == msg {
			return
		}
		// Under the stamp too: an error from the old configuration must
		// not land on the new one (gotcha 213).
		_ = m.db.SetDynamicFolderErrorIf(folderID, msg, stamp)
	}
	prov, ok := m.providers[f.Provider]
	if !ok {
		setError("unknown provider: " + f.Provider)
		return fmt.Errorf("unknown provider %q", f.Provider)
	}
	cfg, err := m.resolveSecrets(f.Config)
	if err != nil {
		// The boot timer fires before a passphrase unlock (or the
		// auto-unlock sidecar) has opened the vault. That is a wait,
		// not a failure: keep the cache and the folder's status as they
		// are; VaultUnlocked refreshes every folder once the token is
		// readable. A user-forced refresh still reports it.
		if errors.Is(err, ErrVaultLocked) && !force {
			return nil
		}
		setError(err.Error())
		return err
	}
	// API network fallback: when the provider config has no explicit
	// choice, the fetch follows the FOLDER's own inheritable Network
	// setting - "the folder goes through the VPN" should mean the
	// API does too, without a second knob. The editor's explicit
	// "Direct" choice is stored as networkDirectSentinel and strips
	// an inherited profile here.
	if err := m.resolveAPINetwork(folderID, cfg); err != nil {
		setError(err.Error())
		return err
	}
	// Timer refreshes must not start a VPN tunnel for a profile-routed
	// provider API; force=true (user action) may. See TunnelDialContext.
	cfg[backgroundRefreshKey] = !force
	entries, err := prov.Fetch(ctx, cfg)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err() // the timer was stopped or restarted: says nothing about the provider
		}
		if errors.Is(err, ErrTunnelWaiting) {
			// Expected idle state, not a failure: keep the cached
			// entries, surface the wait as folder status, and don't
			// spam the log every cycle.
			setError(ErrTunnelWaiting.Error())
			return nil
		}
		setError(err.Error())
		return err
	}

	// Remembered users / credentials of hosts the provider no longer
	// lists go now; the full list, before the folder's filters, so hiding
	// stopped hosts forgets nothing.
	keep := make([]string, 0, len(entries))
	for _, e := range entries {
		keep = append(keep, e.ExternalID)
	}
	// Passwords remembered at the connect prompt live in the vault, not in
	// the prefs table; they go once the prune they belong with committed
	// (while the vault is locked they wait for a later refresh).
	//
	// A file of this machine speaks only for this machine: in a synced
	// profile the host may be in another one's, with what was remembered for
	// it there. Nothing is forgotten for such a folder.
	local := f.Provider == SSHConfig{}.Name()
	if local {
		keep = nil
	}
	pruneVault := func() {
		if m.vault == nil || local {
			return
		}
		keepSet := make(map[string]bool, len(keep))
		for _, k := range keep {
			keepSet[creds.DynPasswordAccount(folderID, k)] = true
		}
		for _, acct := range m.vault.AccountsWithPrefix(creds.DynPasswordPrefix(folderID)) {
			if !keepSet[acct] {
				if err := m.vault.Delete(acct); err != nil {
					log.Printf("inventory %s: forget a saved password: %v", folderID, err)
				}
			}
		}
	}

	taken := map[string]bool{} // addresses the source gave, also to hosts left out below
	for _, e := range entries {
		if !e.AddressUnknown {
			taken[e.Hostname] = true
		}
	}

	// Apply per-folder filter (read from the same config blob).
	filter := filterFromConfig(f.Config)
	entries = filter.Apply(entries)

	// Drop entries that have been pinned into permanent connections.
	// Otherwise the host would appear twice (once as the real
	// connection, once as a dynamic ghost) after every refresh.
	pinnedIDs, perr := m.db.ListPinnedExternalIDs(folderID)
	if perr != nil {
		return perr
	}
	// The same for hosts linked to a connection that stands for them.
	linked, lerr := m.db.ListLinkedExternalIDs(folderID)
	if lerr != nil {
		return lerr
	}
	pinned := make(map[string]struct{}, len(pinnedIDs)+len(linked))
	for x := range pinnedIDs {
		pinned[x] = struct{}{}
	}
	for x := range linked {
		pinned[x] = struct{}{}
	}
	if len(pinned) > 0 {
		filtered := entries[:0]
		for _, e := range entries {
			if _, isPinned := pinned[e.ExternalID]; isPinned {
				continue
			}
			filtered = append(filtered, e)
		}
		entries = filtered
	}

	// Reuse the existing row id for an external_id we already have cached.
	// The id is what a live session's synthetic "dyn:<entryID>" connection id
	// points at (gotcha 50), so minting a fresh uuid every refresh silently
	// detached connected sessions from their tree row: the live dot and the
	// folder's live count vanished on the next refresh. external_id is the
	// provider's stable identity, so it is the right thing to key on. Entries
	// that are genuinely new still get a fresh uuid.
	prevByExternal := map[string]string{}
	if prev, err := m.db.ListDynamicEntries(folderID); err == nil {
		for _, e := range prev {
			if e.ExternalID != "" {
				prevByExternal[e.ExternalID] = e.ID
			}
		}
		if f.LastPulledAt != nil { // else the list is from other settings
			keepAddresses(entries, prev, taken)
		}
	}
	rows := make([]store.DynamicEntry, 0, len(entries))
	for _, e := range entries {
		raw, _ := json.Marshal(json.RawMessage(e.Raw))
		_ = raw // raw is already json; keep as-is
		id := prevByExternal[e.ExternalID]
		if id == "" {
			id = uuid.NewString()
		}
		rows = append(rows, store.DynamicEntry{
			ID:         id,
			FolderID:   folderID,
			ExternalID: e.ExternalID,
			Name:       e.Name,
			Hostname:   e.Hostname,
			Kind:       string(e.Kind),
			Status:     e.Status,
			Tags:       e.Tags,
			Raw:        e.Raw,
		})
	}
	// Skip the destructive replace when nothing changed. Same sync
	// rationale as setError above: a stable inventory re-written every
	// RefreshSeconds kept the profile permanently dirty. Identity is
	// the FUNCTIONAL fields only - row ids regenerate per refresh and
	// Raw carries volatile provider metrics; both deliberately
	// excluded. The write still happens when forced or when an error
	// state needs clearing (last_error -> ''), or when the list has no age
	// (its folder's settings were edited).
	//
	// The prune of what hosts the provider no longer lists commits with the
	// list (or alone when the list is unchanged), under the stamp check: a
	// pull or an edit of the folder meanwhile drops both, never one.
	if !force && f.LastError == "" && f.LastPulledAt != nil && sameDynamicEntries(m.db, f, rows) {
		if local {
			// nothing to prune, see above
		} else if err := m.db.PruneDynamicEntryPrefsIf(folderID, keep, stamp); err != nil {
			if errors.Is(err, store.ErrStaleRefresh) {
				log.Printf("inventory %s: %v; result dropped", folderID, err)
				return nil
			}
			log.Printf("inventory %s: prune remembered settings: %v", folderID, err)
		} else {
			pruneVault()
		}
		if m.onRefresh != nil {
			m.onRefresh(folderID) // UI may still want the "checked" signal
		}
		return nil
	}
	if err := m.db.ReplaceAndPruneIf(folderID, rows, keep, stamp); err != nil {
		if errors.Is(err, store.ErrStaleRefresh) {
			log.Printf("inventory %s: %v; result dropped", folderID, err)
			return nil
		}
		return err
	}
	pruneVault()
	if m.onRefresh != nil {
		m.onRefresh(folderID)
	}
	return nil
}

// keepAddresses gives entries whose address the source could not say this time
// the one they had: a question that got no answer must not make a host
// unreachable until the next refresh. Only the same host under the same name (an
// id can be given to another one), and never an address that the source gave to
// another one now (taken, the address each entry goes by): a login would go to
// the wrong machine.
func keepAddresses(entries []Entry, prev []store.DynamicEntry, taken map[string]bool) {
	had := make(map[string]store.DynamicEntry, len(prev))
	for _, e := range prev {
		had[e.ExternalID] = e
	}
	for i := range entries {
		e := &entries[i]
		if old, ok := had[e.ExternalID]; ok && e.AddressUnknown && old.Name == e.Name && old.Hostname != "" && !taken[old.Hostname] {
			e.Hostname = old.Hostname
		}
	}
}

// sameDynamicEntries reports whether the freshly fetched rows carry
// the same functional content as the cache (order-insensitive; row
// ids and Raw excluded - Raw embeds per-poll metrics like uptime - but for
// what a provider keeps there for the connect).
func sameDynamicEntries(db *store.DB, f *store.DynamicFolder, fresh []store.DynamicEntry) bool {
	current, err := db.ListDynamicEntries(f.FolderID)
	if err != nil || len(current) != len(fresh) {
		return false
	}
	key := func(e store.DynamicEntry) string {
		// Tags compared order-insensitively: some providers build them
		// from a Go map (randomised iteration), so a stable host can
		// emit the same tags in a different order each refresh.
		tags := append([]string(nil), e.Tags...)
		sort.Strings(tags)
		return strings.Join([]string{
			e.ExternalID, e.Name, e.Hostname, e.Kind, e.Status,
			strings.Join(tags, "\x1f"), connectSettings(f.Provider, e.Raw),
		}, "\x1e")
	}
	seen := make(map[string]int, len(current))
	for _, e := range current {
		seen[key(e)]++
	}
	for _, e := range fresh {
		k := key(e)
		if seen[k] == 0 {
			return false
		}
		seen[k]--
	}
	return true
}

// connectSettings is the part of a row's payload that decides how the host is
// reached (user, port, jump hosts): "" for providers that keep none there.
func connectSettings(provider string, raw []byte) string {
	switch provider {
	case SSHConfig{}.Name():
		return string(raw)
	case Ansible{}.Name():
		var h ansibleHost
		if json.Unmarshal(raw, &h) != nil {
			return string(raw)
		}
		vars, _ := json.Marshal(h.Vars) // keys sorted
		return string(vars)
	}
	return ""
}

// SyncTimers brings the timers in line with the folders after a pull: one
// for a folder that is new here or on another interval, none for a folder
// that is gone. The others keep running, so a pull does not make every
// provider answer at once, but for the folders in pulled, which show another
// machine's list now.
func (m *Manager) SyncTimers(pulled []string) {
	folders, err := m.db.ListDynamicFolders()
	if err != nil {
		log.Printf("inventory: ListDynamicFolders: %v", err)
		return
	}
	for _, f := range folders {
		m.mu.Lock()
		every, ok := m.every[f.FolderID]
		m.mu.Unlock()
		if !ok || every != int64(f.RefreshSeconds) {
			m.Restart(f.FolderID) // reads it again: it may have been edited since
		}
	}
	for _, id := range pulled {
		go func() {
			if err := m.Refresh(context.Background(), id, false); err != nil {
				log.Printf("inventory: refresh %s after a pull: %v", id, err)
			}
		}()
	}
	// Every timer is checked against the folder as it is now, not against
	// the list above: one may have been made or deleted meanwhile.
	m.mu.Lock()
	ids := make([]string, 0, len(m.cancels))
	for id := range m.cancels {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		if f, err := m.db.GetDynamicFolder(id); err == nil && f == nil {
			m.Stop(id)
		}
	}
}

// ReloadLocalFiles reads the folders on a file of this machine again, also
// those without a timer: a pull can bring one, or change which file it is.
func (m *Manager) ReloadLocalFiles() {
	folders, err := m.db.ListDynamicFolders()
	if err != nil {
		log.Printf("inventory: ListDynamicFolders: %v", err)
		return
	}
	for _, f := range folders {
		if f.Provider != (SSHConfig{}).Name() {
			continue
		}
		m.startTimer(f) // new here with the pull, or on another interval
		go func(id string) {
			if err := m.Refresh(context.Background(), id, false); err != nil {
				log.Printf("inventory: read %s again: %v", id, err)
			}
		}(f.FolderID)
	}
}

// Restart re-spins the timer for a folder (after a config / interval
// update). Safe to call when the folder has no timer yet.
func (m *Manager) Restart(folderID string) {
	// Read and start as one: of an edit and a pull at the same time, the
	// later one's timer must be on the interval stored last.
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	f, err := m.db.GetDynamicFolder(folderID)
	if err != nil || f == nil {
		return
	}
	m.startTimer(*f)
}

// Stop cancels the timer for a folder. Called from the delete path.
func (m *Manager) Stop(folderID string) {
	m.mu.Lock()
	if cancel, ok := m.cancels[folderID]; ok {
		cancel()
		delete(m.cancels, folderID)
		delete(m.every, folderID)
	}
	m.mu.Unlock()
}

// resolveSecrets pulls token-style credential references out of the
// folder's config and inlines the actual secret into a copy of the
// map before handing it to the provider. The on-disk config keeps
// only the credential id, never the secret.
//
// For proxmox: `api_token_credential_id` → resolves to the credential's
// token_id (config) + vault-stored secret, which are written back as
// `api_token_id` + `api_token_secret` for the provider to consume.
func (m *Manager) resolveSecrets(cfg map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	credID, _ := cfg["api_token_credential_id"].(string)
	if credID == "" || m.vault == nil {
		return out, nil
	}
	cred, err := m.db.GetCredential(credID)
	if err != nil {
		return nil, fmt.Errorf("resolve api token credential: %w", err)
	}
	if cred == nil {
		return nil, fmt.Errorf("api token credential %s not found", credID)
	}
	if cred.Kind != store.CredAPIToken {
		return nil, fmt.Errorf("credential %s is %s, expected api_token", credID, cred.Kind)
	}
	if tokenID, ok := cred.Config["token_id"].(string); ok && tokenID != "" {
		out["api_token_id"] = tokenID
	}
	if cred.VaultKey != nil {
		secret, ok, err := m.vault.Get(*cred.VaultKey)
		if err != nil {
			return nil, fmt.Errorf("vault get token secret: %w", err)
		}
		if !ok {
			if m.vault.Status().Kind == creds.StatusLocked {
				return nil, ErrVaultLocked
			}
			return nil, fmt.Errorf("token secret not in vault for credential %s", credID)
		}
		out["api_token_secret"] = secret
	}
	return out, nil
}

// ResolveConfig returns the folder's provider config with token-style
// credential references inlined (api_token_id + api_token_secret), the
// same map the provider Fetch sees. Exposed so features outside the
// refresh loop (e.g. the VNC console, which needs the Proxmox base_url +
// API token to call vncproxy) can reuse one secret-resolution path
// instead of re-reading credentials. The vault must be unlocked.
func (m *Manager) ResolveConfig(folderID string) (map[string]any, error) {
	df, err := m.db.GetDynamicFolder(folderID)
	if err != nil {
		return nil, err
	}
	if df == nil {
		return nil, fmt.Errorf("dynamic folder %s not found", folderID)
	}
	return m.resolveSecrets(df.Config)
}

// RoutingConfig returns the folder's saved provider config as stored, with
// no secret resolved: enough to pick the API route (APIDialer reads only
// network_profile_id), and it works with the vault locked. A caller that
// re-picks the route on every dial (the Proxmox console) uses this and
// keeps the credentials it resolved once at open.
func (m *Manager) RoutingConfig(folderID string) (map[string]any, error) {
	df, err := m.db.GetDynamicFolder(folderID)
	if err != nil {
		return nil, err
	}
	if df == nil {
		return nil, fmt.Errorf("dynamic folder %s not found", folderID)
	}
	out := make(map[string]any, len(df.Config))
	for k, v := range df.Config {
		out[k] = v
	}
	return out, nil
}

// filterFromConfig pulls the include/exclude lists out of the same
// config blob the provider reads. Keeps everything in one map for
// the UI; the provider ignores filter keys, the filter ignores
// provider keys.
func filterFromConfig(cfg map[string]any) Filter {
	f := Filter{}
	if v, ok := cfg["include_hosts"].(bool); ok && v {
		f.IncludeKinds = append(f.IncludeKinds, KindHost)
	}
	if v, ok := cfg["include_guests"].(bool); ok && v {
		f.IncludeKinds = append(f.IncludeKinds,
			KindGuestVM, KindGuestLXC)
	}
	if v, ok := cfg["tag_whitelist"].([]any); ok {
		for _, t := range v {
			if s, ok := t.(string); ok {
				f.TagWhitelist = append(f.TagWhitelist, s)
			}
		}
	}
	if v, ok := cfg["tag_blacklist"].([]any); ok {
		for _, t := range v {
			if s, ok := t.(string); ok {
				f.TagBlacklist = append(f.TagBlacklist, s)
			}
		}
	}
	if v, ok := cfg["hide_stopped"].(bool); ok {
		f.HideStopped = v
	}
	return f
}

// Preview fetches a provider's current instances for a config that may not
// be saved yet - the editor lists them so the user can pick a bastion before
// creating the folder. Nothing is written. The API is reached directly unless
// the config names a network profile explicitly (an unsaved folder has no
// inherited Network setting to follow).
func (m *Manager) Preview(ctx context.Context, provider string, cfg map[string]any) ([]Entry, error) {
	prov, ok := m.providers[provider]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	resolved, err := m.resolveSecrets(cfg)
	if err != nil {
		return nil, err
	}
	if resolved["network_profile_id"] == networkDirectSentinel {
		resolved["network_profile_id"] = ""
	}
	resolved[backgroundRefreshKey] = false
	entries, err := prov.Fetch(ctx, resolved)
	if err != nil {
		return nil, err
	}
	return filterFromConfig(cfg).Apply(entries), nil
}

// resolveAPINetwork settles cfg["network_profile_id"] for a provider API
// call: an explicit profile stays, the editor's "Direct" choice becomes
// "", and no choice follows the folder's own Network setting. Unknown
// folder network fails rather than send the API token out directly when
// the folder may go through a VPN.
func (m *Manager) resolveAPINetwork(folderID string, cfg map[string]any) error {
	switch cfg["network_profile_id"] {
	case nil, "":
		folders, err := m.db.ListFolders()
		if err != nil {
			return fmt.Errorf("resolve folder network: %w", err)
		}
		fid := folderID
		rs := resolver.ResolveWith(store.Connection{FolderID: &fid}, folders)
		if rs.NetworkProfileID != nil {
			cfg["network_profile_id"] = *rs.NetworkProfileID
		}
	case networkDirectSentinel:
		cfg["network_profile_id"] = ""
	}
	return nil
}

// APIProfile is the network profile a provider API call for folderID goes
// through ("" = direct), without building a dialer: building one for an
// always-on profile starts its tunnel. A caller that dials later (the
// Proxmox console) picks the route here and starts the tunnel on its own
// dial, with that dial's context.
func (m *Manager) APIProfile(folderID string, cfg map[string]any) (string, error) {
	c := make(map[string]any, len(cfg))
	for k, v := range cfg {
		c[k] = v
	}
	if err := m.resolveAPINetwork(folderID, c); err != nil {
		return "", err
	}
	id, _ := c["network_profile_id"].(string)
	return id, nil
}
