package main

// Shared connection catalogs: the app side of the catalog protocol (see
// internal/catalog). This file wires a catalog into the app: adding one,
// signing in, the background sync, slot bindings, a record's local layer,
// the "removed from catalog" actions, and the states the frontend shows.
//
// Two rules hold throughout:
//   - A browser sign-in starts only from an explicit user action (Add,
//     Sign in). A background sync that finds itself signed out records the
//     state and stops; it never opens a browser.
//   - Catalog data alone never starts anything on this machine: auto_start
//     and tunnel_autostart from a catalog are suggestions (materialise drops
//     them), the user enables them in their own layer.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/bitwarden"
	"ssh-tool/internal/catalog"
	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Catalog states, as the frontend shows them on the catalog's root row.
const (
	catStateOK       = "ok"          // synced
	catStateSyncing  = "syncing"     // a pass is running
	catStateNoLogin  = "no_login"    // never signed in on this machine (rows came through profile sync)
	catStateSignedOU = "signed_out"  // the server ended the session; sign in again
	catStateError    = "error"       // the last pass failed (network, server); retried
	catStateLocked   = "locked"      // the vault is locked: no token, no sync
	catStateSignIn   = "signing_in"  // a browser sign-in is waiting
	catStateWaiting  = "waiting"     // waits for a newer profile to be pulled first
	catStateVPN      = "waiting_vpn" // a background pass found the catalog's VPN down
)

const catWaitingMsg = "another machine changed the profile; the catalog syncs after it is pulled"

// catalogRuntime is the in-memory side of all catalogs.
type catalogRuntime struct {
	mu      sync.Mutex
	clients map[string]*catalog.Client
	state   map[string]catalogStatus
	next    map[string]time.Time // earliest next background pass
	signIn  map[string]*signInJob
	// links: each catalog's external_links (GET /api/v1/config), read
	// again on every successful pass; absent until the first one.
	links map[string]map[string]string
	// accessHelp: each catalog's access_help (same read, revision 27):
	// who to ask for access, shown where the user lacks it.
	accessHelp map[string]string
	// vaultServers: each catalog's vault_servers hints (revision 30),
	// backend -> https address; never contacted on our own.
	vaultServers map[string]map[string]string
	// apply serialises catalog writes with a profile-sync pull (MirrorFrom
	// replaces the same rows).
	apply   sync.Mutex
	started bool
	kick    chan struct{}
}

// signInJob is a browser sign-in in progress (cancelled by a newer one, a
// sign-out or a removal).
type signInJob struct {
	cancel context.CancelFunc
	done   chan struct{} // closed when the browser sign-in returned
	once   sync.Once
}

func (j *signInJob) finished() { j.once.Do(func() { close(j.done) }) }

type catalogStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

const catSignedOutMsg = "the catalog ended this machine's session; sign in again"

// catalogOpenBrowser opens the sign-in page. Only CatalogSignIn calls it
// (a test swaps it to prove nothing else does).
var catalogOpenBrowser = func(u string) {
	// Logged so a headless (server-mode) run, or a machine whose browser
	// did not open, can still be signed in by hand. The URL carries no
	// secret: the PKCE verifier never leaves this process, and the
	// redirect goes to this machine's loopback listener, so only a
	// browser on this machine can complete the sign-in.
	log.Printf("catalog: sign in at %s", u)
	_ = BrowserOpenURL(u)
}

// errCatalogOwned is what a write to a catalog record answers in the app.
var errCatalogOwned = errors.New("this record comes from a shared catalog and is read-only here; local settings can be changed in its editor")

func (a *App) catRT() *catalogRuntime {
	a.catalogs.mu.Lock()
	defer a.catalogs.mu.Unlock()
	if a.catalogs.clients == nil {
		a.catalogs.clients = map[string]*catalog.Client{}
		a.catalogs.state = map[string]catalogStatus{}
		a.catalogs.next = map[string]time.Time{}
		a.catalogs.signIn = map[string]*signInJob{}
		a.catalogs.links = map[string]map[string]string{}
		a.catalogs.accessHelp = map[string]string{}
		a.catalogs.vaultServers = map[string]map[string]string{}
		a.catalogs.kick = make(chan struct{}, 1)
	}
	return &a.catalogs
}

// vaultTokens keeps one catalog's refresh token in the vault under the
// machine-scoped key (creds.CatalogTokenAccount).
type vaultTokens struct {
	a  *App
	id string
}

func (t vaultTokens) Load() (string, error) {
	v, ok, err := t.a.vault.Get(creds.CatalogTokenAccount(t.id))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return v, nil
}

func (t vaultTokens) Save(rt string) error {
	if rt == "" {
		return t.a.vault.Delete(creds.CatalogTokenAccount(t.id))
	}
	return t.a.vault.Put(creds.CatalogTokenAccount(t.id), rt)
}

func (a *App) catalogClient(cat *store.Catalog) (*catalog.Client, error) {
	rt := a.catRT()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if c, ok := rt.clients[cat.ID]; ok && c.BaseURL == strings.TrimRight(cat.BaseURL, "/") {
		return c, nil
	}
	c, err := catalog.NewClient(cat.BaseURL, "ssh-tool/"+appVersion, vaultTokens{a: a, id: cat.ID})
	if err != nil {
		return nil, err
	}
	c.DeviceName = catalogDeviceName()
	id := cat.ID
	c.HTTP = a.catalogHTTPClient(func() (string, error) { return a.catalogNetworkErr(id) })
	rt.clients[cat.ID] = c
	return c, nil
}

func (a *App) setCatalogState(id, state, msg string) {
	rt := a.catRT()
	rt.mu.Lock()
	prev := rt.state[id]
	rt.state[id] = catalogStatus{State: state, Error: msg}
	rt.mu.Unlock()
	if prev.State != state || prev.Error != msg {
		EventsEmit("catalog_status", map[string]any{"catalog_id": id, "state": state, "error": msg})
	}
}

// hasCatalogToken: is there a refresh token on this machine? An error is
// the locked vault.
func (a *App) hasCatalogToken(id string) (bool, error) {
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return false, bitwarden.ErrVaultLocked
	}
	v, err := vaultTokens{a: a, id: id}.Load()
	return v != "", err
}

// CatalogInfo is one catalog as the frontend lists it.
type CatalogInfo struct {
	store.Catalog
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
	Slots   int    `json:"slots"`
	Unbound int    `json:"unbound"`
	Removed int    `json:"removed"`
	// IconImageID: the catalog's own icon (its root folder's image), ""
	// for none.
	IconImageID string `json:"icon_image_id,omitempty"`
	// NetworkProfileID: the network profile the catalog's traffic goes
	// through, "" for direct.
	NetworkProfileID string `json:"network_profile_id"`
	// AccessHelp: the catalog's "who to ask for access" line (revision
	// 27), "" when it has none or was not read yet.
	AccessHelp string `json:"access_help,omitempty"`
	// VaultServers: the team's external-secret servers the catalog names
	// (revision 30), backend -> https address; a hint for "Add this
	// server", never contacted by the app on its own.
	VaultServers map[string]string `json:"vault_servers,omitempty"`
	// DeviceRename: the server can rename this device (revision 31).
	DeviceRename bool `json:"device_rename,omitempty"`
}

func (a *App) catalogInfo(c store.Catalog) CatalogInfo {
	info := CatalogInfo{Catalog: c}
	rt := a.catRT()
	rt.mu.Lock()
	st, known := rt.state[c.ID]
	info.AccessHelp = rt.accessHelp[c.ID]
	info.VaultServers = rt.vaultServers[c.ID]
	rt.mu.Unlock()
	info.DeviceRename = c.ProtocolRevision >= catalog.DeviceRenameRevision
	// A locked vault hides every token: that is what the user has to fix
	// first, whatever the last pass said.
	vaultLocked := a.vault == nil || a.vault.Status().Kind != creds.StatusUnlocked
	switch {
	case vaultLocked && st.State != catStateSignIn:
		info.State = catStateLocked
	case known && st.State != catStateOK && st.State != catStateError:
		info.State, info.Error = st.State, st.Error
	default:
		has, err := a.hasCatalogToken(c.ID)
		switch {
		case err != nil:
			info.State = catStateLocked
		case !has && (known && st.State == catStateSignedOU || c.LastError == catSignedOutMsg):
			info.State, info.Error = catStateSignedOU, catSignedOutMsg
		case !has:
			info.State = catStateNoLogin
		case known:
			info.State, info.Error = st.State, st.Error
		case c.LastError != "":
			info.State, info.Error = catStateError, c.LastError
		default:
			info.State = catStateOK
		}
	}
	var icon sql.NullString
	_ = a.db.Conn().QueryRow(`SELECT icon_image_id FROM folders WHERE id = ?`, c.RootFolderID).Scan(&icon)
	info.IconImageID = icon.String
	info.NetworkProfileID = a.catalogNetwork(c.ID)
	slots, _ := a.db.ListCatalogSlots(c.ID)
	info.Slots = len(slots)
	for _, s := range a.catalogSlotInfos(c.ID, slots) {
		if s.State == "unbound" && !s.Covered {
			info.Unbound++
		}
	}
	_ = a.db.Conn().QueryRow(`SELECT (SELECT COUNT(*) FROM connections WHERE catalog_id = ? AND catalog_state = 'removed')
		+ (SELECT COUNT(*) FROM folders WHERE catalog_id = ? AND catalog_state = 'removed')`, c.ID, c.ID).Scan(&info.Removed)
	return info
}

// CatalogList returns every attached catalog with its state.
func (a *App) CatalogList() ([]CatalogInfo, error) {
	cats, err := a.db.ListCatalogs()
	if err != nil {
		return nil, err
	}
	out := make([]CatalogInfo, 0, len(cats))
	for _, c := range cats {
		out = append(out, a.catalogInfo(c))
	}
	return out, nil
}

// CatalogAdd attaches a catalog by its base URL and starts the browser
// sign-in (an explicit user action). The catalog stays attached when the
// sign-in is cancelled or fails; Sign in tries again.
func (a *App) CatalogAdd(baseURL, networkProfileID string) (*CatalogInfo, error) {
	u, err := catalog.ValidateBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	probe, err := catalog.NewClient(u, "ssh-tool/"+appVersion, vaultTokens{a: a, id: ""})
	if err != nil {
		return nil, err
	}
	a.useCatalogNetwork(probe, networkProfileID)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	meta, err := probe.Meta(ctx)
	cancel()
	if err != nil {
		return nil, err
	}
	// One attachment per server: a second one would hold the same records
	// twice (two roots, slots bound twice, two sessions), with nothing to
	// gain - another account on the same server is a sign-out and sign-in.
	cats, _ := a.db.ListCatalogs()
	for _, c := range cats {
		if catalog.SameServer(c.BaseURL, u) {
			return nil, fmt.Errorf("this catalog server is already attached as %q; to use another account there, sign out and sign in again", c.Name)
		}
	}
	name := strings.TrimSpace(meta.Server.Name)
	if name == "" {
		name = "Catalog"
	}
	cat, err := a.db.CreateCatalog(store.NewCatalog{Name: name, BaseURL: u, ServerName: meta.Server.Name, ProtocolRevision: int64(meta.Protocol.Revision)})
	if err != nil {
		return nil, err
	}
	if err := a.saveCatalogNetwork(cat, networkProfileID); err != nil {
		// Attached, but the next calls would go direct: say so rather
		// than sign in on a route the user did not choose.
		EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
		info := a.catalogInfo(*cat)
		return &info, fmt.Errorf("the catalog is attached, but %v; set its Network under Edit, then sign in", err)
	}
	a.recordAudit("catalog.add", cat.ID, map[string]string{"base_url": u})
	EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
	go a.catalogIconPass(cat, false)
	info := a.catalogInfo(*cat)
	if err := a.CatalogSignIn(cat.ID); err != nil {
		info = a.catalogInfo(*cat)
		return &info, err
	}
	info = a.catalogInfo(*cat)
	return &info, nil
}

// CatalogSignIn opens the browser sign-in for a catalog and, once it
// completes, syncs. Explicit user action only. Desktop only in this
// version: a phone gets the catalog's rows through profile sync.
func (a *App) CatalogSignIn(id string) error {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return fmt.Errorf("sign in to the catalog on a desktop; this device gets its connections through profile sync")
	}
	if a.vault.Status().Kind != creds.StatusUnlocked {
		return fmt.Errorf("unlock the vault first: the catalog sign-in is kept there")
	}
	cat, err := a.db.GetCatalog(id)
	if err != nil {
		return err
	}
	c, err := a.catalogClient(cat)
	if err != nil {
		return err
	}
	rt := a.catRT()
	ctx, cancel := context.WithCancel(context.Background())
	job := &signInJob{cancel: cancel, done: make(chan struct{})}
	rt.mu.Lock()
	if prev := rt.signIn[id]; prev != nil {
		prev.cancel()
	}
	rt.signIn[id] = job
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		if rt.signIn[id] == job { // a newer sign-in owns the entry otherwise
			delete(rt.signIn, id)
		}
		rt.mu.Unlock()
		cancel()
		job.finished()
	}()
	a.setCatalogState(id, catStateSignIn, "")
	err = c.SignIn(ctx, catalogOpenBrowser)
	job.finished()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err() // signed out or removed while it finished
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			a.setCatalogState(id, catStateNoLogin, "")
			return fmt.Errorf("sign-in cancelled")
		}
		a.setCatalogState(id, catStateNoLogin, err.Error())
		return err
	}
	return a.catalogSignedIn(cat, c, "browser")
}

// catalogSignedIn finishes a sign-in (browser or enrollment code): records
// who is signed in, starts from a full snapshot when that is someone else
// than before, and syncs.
func (a *App) catalogSignedIn(cat *store.Catalog, c *catalog.Client, via string) error {
	id := cat.ID
	w, err := c.WhoAmI(context.Background())
	if err != nil {
		a.setCatalogState(id, catStateError, err.Error())
		return err
	}
	// Someone else signed in on this profile: their view differs, start
	// from a full snapshot.
	if cat.Subject != "" && cat.Subject != w.Subject {
		_ = a.db.ResetCatalogCursor(id)
	}
	meta, _ := c.Meta(context.Background())
	server, rev := cat.ServerName, cat.ProtocolRevision
	if meta != nil {
		server, rev = meta.Server.Name, int64(meta.Protocol.Revision)
	}
	_ = a.db.UpdateCatalogAccount(id, w.Subject, w.Name, server, rev)
	a.setCatalogAdmin(id, w.CanWriteCatalogSlots())
	_ = a.db.SetCatalogSyncState(id, "", nil, "")
	a.recordAudit("catalog.sign_in", id, map[string]string{"account": w.Name, "via": via})
	a.setCatalogState(id, catStateOK, "")
	go a.catalogSyncNow(id, true)
	return nil
}

// CatalogCancelSignIn gives up a sign-in that is waiting in the browser.
func (a *App) CatalogCancelSignIn(id string) {
	rt := a.catRT()
	rt.mu.Lock()
	j := rt.signIn[id]
	rt.mu.Unlock()
	if j != nil {
		j.cancel()
	}
}

// CatalogSignOut ends the session at the server and forgets this
// machine's token. The rows stay.
func (a *App) CatalogSignOut(id string) error {
	stopIconUploads(id)
	// A browser sign-in still waiting must not store a token afterwards.
	rt := a.catRT()
	rt.mu.Lock()
	j := rt.signIn[id]
	if j != nil {
		j.cancel()
		delete(rt.signIn, id)
	}
	rt.mu.Unlock()
	if j != nil {
		// Let it return before the tokens are cleared, so its last write
		// cannot land after the sign-out.
		select {
		case <-j.done:
		case <-time.After(10 * time.Second):
		}
	}
	cat, err := a.db.GetCatalog(id)
	if err != nil {
		return err
	}
	if c, err := a.catalogClient(cat); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := c.Revoke(ctx); err != nil {
			log.Printf("catalog %s: revoke: %v", cat.Name, err)
		}
		cancel()
	}
	// Revoked above, so a copy left on disk opens nothing.
	if err := (vaultTokens{a: a, id: id}).Save(""); err != nil {
		log.Printf("catalog %s: forget the session token: %v", cat.Name, err)
	}
	a.recordAudit("catalog.sign_out", id, nil)
	a.setCatalogState(id, catStateNoLogin, "")
	return nil
}

// CatalogRemove detaches a catalog: signs out and deletes its rows, slots,
// bindings, local layers and the credentials made for it.
func (a *App) CatalogRemove(id string) error {
	_ = a.CatalogSignOut(id)
	rt := a.catRT()
	rt.apply.Lock()
	err := a.db.WithCatalogWriter(func(tx *sql.Tx) error { return a.db.DeleteCatalogTx(tx, id) })
	rt.apply.Unlock()
	if err != nil {
		return err
	}
	a.forgetCatalog(id)
	a.recordAudit("catalog.remove", id, nil)
	EventsEmit("catalog_changed", map[string]any{"catalog_id": id})
	return nil
}

// CatalogSetConfig renames a catalog or changes its sync interval.
func (a *App) CatalogSetConfig(id, name string, intervalSec int64) error {
	if err := a.db.UpdateCatalogConfig(id, name, intervalSec); err != nil {
		return err
	}
	EventsEmit("catalog_changed", map[string]any{"catalog_id": id})
	return nil
}

// CatalogSyncNow runs a pass now (the user's "Sync now").
func (a *App) CatalogSyncNow(id string) error {
	return a.catalogSyncNow(id, false)
}

// catalogBitwardenProbe asks a registered Bitwarden server's vault whether
// it holds an item.
// catalogFieldReadable: the item is on the server and the field a
// catalog-made credential would read (password unless the slot names
// another) holds something.
func (a *App) catalogFieldReadable(serverID, cipherID, field string) (bool, error) {
	if a.bitwarden == nil {
		return false, fmt.Errorf("bitwarden not ready")
	}
	if field == "" {
		field = "password"
	}
	_, _, err := a.bitwarden.Resolve(store.BitwardenRef{ServerID: serverID, CipherID: cipherID, Field: field})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, bitwarden.ErrCipherNotFound) || errors.Is(err, bitwarden.ErrFieldEmpty) {
		return false, nil
	}
	return false, err
}

func (a *App) catalogBitwardenProbe(serverID, cipherID string) (bool, error) {
	return a.catalogBitwardenProbeCtx(context.Background(), serverID, cipherID)
}

func (a *App) catalogBitwardenProbeCtx(ctx context.Context, serverID, cipherID string) (bool, error) {
	if a.bitwarden == nil {
		return false, fmt.Errorf("bitwarden not ready")
	}
	_, _, err := a.bitwarden.ResolveCtx(ctx, store.BitwardenRef{ServerID: serverID, CipherID: cipherID, Field: "password"})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, bitwarden.ErrCipherNotFound) {
		return false, nil
	}
	if errors.Is(err, bitwarden.ErrFieldEmpty) {
		return true, nil // the item is there, it just has no password
	}
	return false, err
}

// catalogSyncNow runs one pass for a catalog. background=true is the
// scheduler: it never starts a sign-in, it records the state and stops.
func (a *App) catalogSyncNow(id string, background bool) error {
	began := askedNow(context.Background()) // before the wait for another pass
	cat, err := a.db.GetCatalog(id)
	if err != nil {
		return err
	}
	has, err := a.hasCatalogToken(id)
	if err != nil {
		a.setCatalogState(id, catStateLocked, "")
		return fmt.Errorf("unlock the vault first")
	}
	if !has {
		rt := a.catRT()
		rt.mu.Lock()
		st := rt.state[id].State
		rt.mu.Unlock()
		if st != catStateSignedOU && cat.LastError != catSignedOutMsg {
			a.setCatalogState(id, catStateNoLogin, "")
		}
		return catalog.ErrSignedOut
	}
	if a.profileRemoteAhead() {
		// A machine of this user may have published a folder this
		// machine still holds locally: the profile pull converts it,
		// a catalog pass first would add the records as copies.
		a.setCatalogState(id, catStateWaiting, catWaitingMsg)
		rt := a.catRT()
		rt.mu.Lock()
		rt.next[id] = time.Now().Add(time.Minute)
		rt.mu.Unlock()
		return errors.New(catWaitingMsg)
	}
	c, err := a.catalogClient(cat)
	if err != nil {
		return err
	}
	a.setCatalogState(id, catStateSyncing, "")
	rt := a.catRT()
	rt.apply.Lock()
	probeCtx := began
	if background {
		probeCtx = withBackgroundStart(probeCtx)
	}
	probe := func(serverID, cipherID string) (bool, error) {
		return a.catalogBitwardenProbeCtx(probeCtx, serverID, cipherID)
	}
	ext, perr := catalog.PrepareExternal(a.db, cat, probe)
	if perr != nil {
		log.Printf("catalog %s: external references: %v", cat.Name, perr)
	}
	base := context.Background()
	if background {
		base = catalogBackground(base)
	}
	ctx, cancel := context.WithTimeout(base, 5*time.Minute)
	res, err := catalog.Sync(ctx, a.db, cat, c, ext)
	cancel()
	if err == nil && res.Upserted+res.Removed > 0 {
		// The slots may have changed: prepare external references again
		// for what arrived, and materialise with them.
		if ext2, perr := catalog.PrepareExternal(a.db, cat, probe); perr == nil {
			err = catalog.Materialise(a.db, id, ext2)
		}
	}
	rt.apply.Unlock()
	if err == nil {
		a.catalogImagesPass(cat, c, background)
		a.refreshCatalogLinks(cat, c, base)
	}
	interval := time.Duration(cat.SyncIntervalSec) * time.Second
	if interval < time.Minute {
		interval = time.Minute
	}
	next := time.Now().Add(interval)
	var ra *catalog.RetryAfterError
	switch {
	case err == nil:
		_ = a.db.SetCatalogSyncState(id, "", nil, "")
		a.setCatalogState(id, catStateOK, "")
		if res.Upserted+res.Removed+res.Kept > 0 || res.Reset {
			a.mcpSweepGrants()
			EventsEmit("catalog_changed", map[string]any{"catalog_id": id, "result": res})
		}
	case errors.Is(err, catalog.ErrSignedOut):
		// Kept in last_error too, so "signed out" survives a restart
		// instead of turning into "never signed in".
		_ = a.db.SetCatalogSyncState(id, "", nil, catSignedOutMsg)
		a.setCatalogState(id, catStateSignedOU, catSignedOutMsg)
		a.recordAudit("catalog.signed_out", id, nil)
	case catalogNetworkWaiting(err):
		// A background pass and the catalog's VPN is not up: wait for it,
		// as an inventory refresh does. Not an issue, and the last good
		// sync stays what it was.
		a.setCatalogState(id, catStateVPN, a.catalogWaitingVPNMsg(id))
		next = time.Now().Add(time.Minute)
	case background && profileBusyOwner(err) != "":
		// The catalog's WireGuard profile is up on another machine of
		// this user. A background pass never asks to take it over (it
		// would ask every few minutes); the state says so, and Sync now
		// offers the take-over.
		a.setCatalogState(id, catStateVPN, a.catalogNetworkName(id)+" is in use on "+profileBusyOwner(err)+": Sync now to take it over")
		// Look again soon, so a tunnel that comes up here or is freed
		// there is used without waiting out the sync interval; each look
		// is one presence read.
		next = time.Now().Add(2 * time.Minute)
	case errors.As(err, &ra):
		next = time.Now().Add(ra.Wait)
		a.setCatalogState(id, catStateError, catalogShortError(err))
	default:
		short := catalogShortError(err)
		_ = a.db.SetCatalogSyncState(id, "", nil, short)
		a.setCatalogState(id, catStateError, short)
	}
	rt.mu.Lock()
	rt.next[id] = next
	rt.mu.Unlock()
	if err != nil {
		log.Printf("catalog %s: sync: %v", cat.Name, err)
	}
	return err
}

// catalogIconPass brings the catalog's own icon (server.icon, revision 5)
// in step: anonymous, so it also runs before a sign-in (on Add). Failures
// only log; the next pass tries again.
func (a *App) catalogIconPass(cat *store.Catalog, background bool) {
	c, err := a.catalogClient(cat)
	if err != nil {
		return
	}
	base := context.Background()
	if background {
		base = catalogBackground(base)
	}
	ctx, cancel := context.WithTimeout(base, time.Minute)
	defer cancel()
	changed, err := catalog.SyncServerIcon(ctx, a.db, cat, c)
	if err != nil {
		log.Printf("catalog %s: server icon: %v", cat.Name, err)
		return
	}
	if changed {
		if _, err := catalog.PruneImages(a.db); err != nil {
			log.Printf("catalog: prune images: %v", err)
		}
		EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
	}
}

// catalogImagesPass fetches the icon images the catalog's records name and
// this machine lacks, materialises again when any arrived, and drops
// cached images nothing uses any more. Failures only log: the rows show
// the default icon and the next pass tries again.
func (a *App) catalogImagesPass(cat *store.Catalog, c *catalog.Client, background bool) {
	base := context.Background()
	if background {
		base = catalogBackground(base)
	}
	ctx, cancel := context.WithTimeout(base, 2*time.Minute)
	defer cancel()
	a.catalogIconPass(cat, background)
	n, err := catalog.FetchImages(ctx, a.db, cat.ID, c)
	if err != nil {
		log.Printf("catalog %s: images: %v", cat.Name, err)
	}
	if n > 0 {
		rt := a.catRT()
		rt.apply.Lock()
		ext, _ := catalog.PrepareExternal(a.db, cat, nil)
		if err := catalog.Materialise(a.db, cat.ID, ext); err != nil {
			log.Printf("catalog %s: materialise: %v", cat.Name, err)
		}
		rt.apply.Unlock()
		EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
	}
	if _, err := catalog.PruneImages(a.db); err != nil {
		log.Printf("catalog: prune images: %v", err)
	}
	a.startIconUploads(cat, c, background)
}

// startCatalogScheduler runs the background passes. A catalog is synced
// when its interval is up, the vault is open and this machine holds a
// token; a signed-out catalog waits for the user.
func (a *App) startCatalogScheduler() {
	rt := a.catRT()
	rt.mu.Lock()
	if rt.started {
		rt.mu.Unlock()
		return
	}
	rt.started = true
	kick := rt.kick
	rt.mu.Unlock()
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		first := time.After(15 * time.Second)
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-first:
			case <-tick.C:
			case <-kick:
			}
			a.catalogSchedulerPass()
		}
	}()
}

func (a *App) catalogSchedulerPass() {
	if a.db == nil || a.vault == nil || a.vault.Status().Kind != creds.StatusUnlocked {
		return
	}
	cats, err := a.db.ListCatalogs()
	if err != nil {
		return
	}
	rt := a.catRT()
	for _, c := range cats {
		rt.mu.Lock()
		next, st := rt.next[c.ID], rt.state[c.ID].State
		signing := rt.signIn[c.ID] != nil
		rt.mu.Unlock()
		if signing || st == catStateSignedOU || st == catStateSyncing || time.Now().Before(next) {
			continue
		}
		if has, err := a.hasCatalogToken(c.ID); err != nil || !has {
			continue
		}
		_ = a.catalogSyncNow(c.ID, true)
	}
}

// catalogVaultLocked: every catalog shows "vault locked" until unlock.
func (a *App) catalogVaultLocked() {
	cats, err := a.db.ListCatalogs()
	if err != nil {
		return
	}
	for _, c := range cats {
		a.setCatalogState(c.ID, catStateLocked, "")
	}
}

// catalogAfterProfilePull: a catalog that waited for the profile syncs
// now.
func (a *App) catalogAfterProfilePull() {
	rt := a.catRT()
	rt.mu.Lock()
	woke := false
	for id, st := range rt.state {
		if st.State == catStateWaiting {
			delete(rt.state, id)
			delete(rt.next, id)
			woke = true
		}
	}
	rt.mu.Unlock()
	if woke {
		select {
		case rt.kick <- struct{}{}:
		default:
		}
	}
}

// catalogVaultUnlocked: the tokens are readable now; sync without waiting
// for the next tick.
func (a *App) catalogVaultUnlocked() {
	rt := a.catRT()
	rt.mu.Lock()
	for id, st := range rt.state {
		if st.State == catStateLocked {
			delete(rt.state, id)
		}
	}
	for id := range rt.next {
		delete(rt.next, id)
	}
	rt.mu.Unlock()
	EventsEmit("catalog_changed", map[string]any{})
	select {
	case rt.kick <- struct{}{}:
	default:
	}
}

// rematerialiseCatalogs re-translates every catalog after something its
// references point at changed (a credential, network profile or connection
// deleted, a binding or layer set).
func (a *App) rematerialiseCatalogs() { a.rematerialiseCatalogsWith(nil) }

// catalogBitwardenChanged runs after a Bitwarden server is added or synced:
// the external slots no server could take before (none registered, or the
// item not found in any vault) are picked again, probing the vaults, so the
// user does not wait for the next catalog pass. It may reach the network,
// so callers run it in a goroutine.
func (a *App) catalogBitwardenChanged() { a.rematerialiseCatalogsWith(a.catalogBitwardenProbe) }

func (a *App) rematerialiseCatalogsWith(probe catalog.ItemProbe) {
	cats, err := a.db.ListCatalogs()
	if err != nil || len(cats) == 0 {
		return
	}
	rt := a.catRT()
	rt.apply.Lock()
	defer rt.apply.Unlock()
	for _, c := range cats {
		c := c
		ext, err := catalog.PrepareExternal(a.db, &c, probe)
		if err != nil {
			// Without the resolver every external slot would be written
			// as unbound: leave this catalog as it is.
			log.Printf("catalog %s: external references: %v", c.Name, err)
			continue
		}
		if err := catalog.Materialise(a.db, c.ID, ext); err != nil {
			log.Printf("catalog %s: materialise: %v", c.Name, err)
		}
	}
	EventsEmit("catalog_changed", map[string]any{})
}

// rematerialiseCatalog redoes one catalog with the probe and returns what
// went wrong, for a caller that must undo its own change on failure.
func (a *App) rematerialiseCatalog(cat *store.Catalog, probe catalog.ItemProbe) error {
	rt := a.catRT()
	rt.apply.Lock()
	defer rt.apply.Unlock()
	defer EventsEmit("catalog_changed", map[string]any{})
	ext, err := catalog.PrepareExternal(a.db, cat, probe)
	if err != nil {
		return err
	}
	return catalog.Materialise(a.db, cat.ID, ext)
}

// Slots ------------------------------------------------------------------

// CatalogSlotInfo is a slot with what it is bound to on this machine.
type CatalogSlotInfo struct {
	store.CatalogSlot
	// State: "bound" (to TargetID), "external" (resolved through a
	// Bitwarden server), "unbound".
	State      string `json:"state"`
	TargetID   string `json:"target_id,omitempty"`
	TargetName string `json:"target_name,omitempty"`
	// TargetGone: bound to something since deleted (counts as unbound).
	TargetGone bool `json:"target_gone,omitempty"`
	// UsedBy: how many catalog records name the slot here.
	UsedBy int `json:"used_by"`
	// CanWrite: this user may rename or delete it; FolderName: where it
	// is defined.
	CanWrite   bool   `json:"can_write"`
	FolderName string `json:"folder_name"`
	// Skipped: an unbound slot whose one-time code the user types
	// themselves on this machine (the connect dialog's skip).
	Skipped bool `json:"skipped,omitempty"`
	// Covered: unbound, but no catalog connection uses it any more: each
	// one that names it has the user's own value (My settings) in its
	// place. Nothing to bind; binding would still serve new records.
	Covered bool `json:"covered,omitempty"`
	// OpenURL: the item in the backend's web vault, from the catalog's
	// external_links (https only); "" when the catalog has no link for it.
	OpenURL string `json:"open_url,omitempty"`
	// OverridesExternal: bound by this user, while the catalog names a
	// Bitwarden / Vaultwarden item for it (the slot became external after
	// the user bound it, or was bound by hand anyway). The binding wins;
	// CatalogUseExternal drops it. VaultServers: how many Bitwarden /
	// Vaultwarden servers are registered here (0 = the item cannot be
	// reached until one is added).
	OverridesExternal bool `json:"overrides_external,omitempty"`
	VaultServers      int  `json:"vault_servers,omitempty"`
}

// refreshCatalogLinks reads the catalog's external_links after a pass. A
// failed read keeps the links of the last one.
func (a *App) refreshCatalogLinks(cat *store.Catalog, c *catalog.Client, base context.Context) {
	ctx, cancel := context.WithTimeout(base, 20*time.Second)
	defer cancel()
	// The stored revision decides which features the app offers; it was
	// only set at sign-in, so a server upgraded since stayed at its old
	// revision until the next sign-in.
	if m, err := c.FreshMeta(ctx); err == nil {
		if rev := int64(m.Protocol.Revision); rev != cat.ProtocolRevision || m.Server.Name != cat.ServerName {
			if err := a.db.SetCatalogServer(cat.ID, m.Server.Name, rev); err == nil {
				log.Printf("catalog %s: server now at protocol revision %d", cat.Name, rev)
				cat.ProtocolRevision, cat.ServerName = rev, m.Server.Name
				EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
			}
		}
	}
	cfg, err := c.Config(ctx)
	if err != nil {
		log.Printf("catalog %s: reading its config: %v", cat.Name, err)
		return
	}
	links := map[string]string{}
	for k, v := range cfg.ExternalLinks {
		links[strings.ToLower(k)] = v
	}
	help := catalogAccessHelp(cfg.AccessHelp)
	vault := catalog.VaultServerHints(cfg.VaultServers)
	rt := a.catRT()
	rt.mu.Lock()
	prev, had := rt.links[cat.ID]
	rt.links[cat.ID] = links
	prevHelp := rt.accessHelp[cat.ID]
	rt.accessHelp[cat.ID] = help
	prevVault := rt.vaultServers[cat.ID]
	rt.vaultServers[cat.ID] = vault
	rt.mu.Unlock()
	if (had && !maps.Equal(prev, links)) || (!had && len(links) > 0) || help != prevHelp || !maps.Equal(prevVault, vault) {
		// The open placeholder list reloads on this; a pass with no
		// record changes emits nothing else.
		EventsEmit("catalog_changed", map[string]any{"catalog_id": cat.ID})
	}
}

// catalogAccessHelp cleans a server's access_help for display: one line
// (control characters and newlines become spaces), trimmed, at most 500
// characters as the protocol promises (a longer one is cut, not trusted).
func catalogAccessHelp(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500])
	}
	return s
}

// catalogSlotLink is the "open in the backend" link of an external slot.
func (a *App) catalogSlotLink(catalogID string, s store.CatalogSlot) string {
	if s.Kind != "external" || s.Backend == "" {
		return ""
	}
	rt := a.catRT()
	rt.mu.Lock()
	links := rt.links[catalogID]
	rt.mu.Unlock()
	return catalog.ExternalLink(links, s.Backend, s.ExternalRefJSON)
}

// catalogLevelName is where a catalog-level slot lives, as the app shows it.
const catalogLevelName = "All spaces"

func (a *App) catalogSlotInfos(catalogID string, slots []store.CatalogSlot) []CatalogSlotInfo {
	bindings, _ := a.db.ListCatalogBindings(catalogID)
	bound := map[string]store.CatalogBinding{}
	for _, b := range bindings {
		bound[b.SlotUUID] = b
	}
	skipped := a.otpSkipped()
	needed := a.catalogSlotsInUse(catalogID)
	vaultServers := 0
	if servers, err := a.db.ListBitwardenServers(); err == nil {
		vaultServers = len(servers)
	}
	out := make([]CatalogSlotInfo, 0, len(slots))
	for _, s := range slots {
		info := CatalogSlotInfo{CatalogSlot: s, State: "unbound", Skipped: skipped[catalogID+"/"+s.UUID], OpenURL: a.catalogSlotLink(catalogID, s)}
		if ok, lid := a.slotFolderWritable(catalogID, s.FolderUUID); lid != "" || s.FolderUUID == "" {
			info.CanWrite = ok && runtime.GOOS != "android" && runtime.GOOS != "ios"
			if s.FolderUUID == "" {
				info.FolderName = catalogLevelName
			} else if f, err := a.db.GetFolder(lid); err == nil {
				info.FolderName = f.Name
			}
		}
		if b, ok := bound[s.UUID]; ok {
			info.TargetID = b.TargetID
			name, ok := a.catalogTargetName(b.Kind, b.TargetID)
			if ok {
				info.State, info.TargetName = "bound", name
			} else {
				info.TargetGone = true
			}
			if s.Type == "cred" && s.Kind == "external" && strings.EqualFold(s.Backend, catalog.BackendBitwarden) {
				info.OverridesExternal, info.VaultServers = true, vaultServers
			}
		} else if s.Kind == "external" {
			id := store.CatalogCredentialID(catalogID, s.UUID)
			if cred, err := a.db.GetCredential(id); err == nil {
				info.State, info.TargetID, info.TargetName = "external", id, cred.Name
			}
		}
		_ = a.db.Conn().QueryRow(`SELECT (SELECT COUNT(*) FROM connections WHERE catalog_id = ? AND instr(catalog_json, ?) > 0)
			+ (SELECT COUNT(*) FROM folders WHERE catalog_id = ? AND instr(catalog_json, ?) > 0)`,
			catalogID, s.UUID, catalogID, s.UUID).Scan(&info.UsedBy)
		info.Covered = info.State == "unbound" && !info.TargetGone && info.UsedBy > 0 && needed != nil && !needed[s.UUID]
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// catalogSlotsInUse: the slots whose unbound marker is still in the
// effective settings of some catalog connection (nil when that cannot be
// told; then nothing counts as covered).
func (a *App) catalogSlotsInUse(catalogID string) map[string]bool {
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil
	}
	prefix := store.CatalogUnboundRef(catalogID, "")
	out := map[string]bool{}
	for _, c := range conns {
		if c.CatalogID == nil || *c.CatalogID != catalogID || c.CatalogState == "removed" {
			continue
		}
		b, err := json.Marshal(resolver.EffectiveOverrides(c, folders))
		if err != nil {
			return nil
		}
		for rest := string(b); ; {
			i := strings.Index(rest, prefix)
			if i < 0 {
				break
			}
			rest = rest[i+len(prefix):]
			j := strings.IndexByte(rest, '"')
			if j < 0 {
				break
			}
			out[rest[:j]] = true
		}
	}
	return out
}

func (a *App) catalogTargetName(kind, id string) (string, bool) {
	switch kind {
	case "cred":
		if c, err := a.db.GetCredential(id); err == nil {
			return c.Name, true
		}
	case "net":
		if p, err := a.db.GetNetworkProfile(id); err == nil {
			return p.Name, true
		}
	case "jump":
		if c, err := a.db.GetConnection(id); err == nil {
			return c.Name, true
		}
		if strings.HasPrefix(id, "dyn:") {
			return id, true
		}
	}
	return "", false
}

// CatalogSlots lists a catalog's slots with their bindings.
func (a *App) CatalogSlots(catalogID string) ([]CatalogSlotInfo, error) {
	slots, err := a.db.ListCatalogSlots(catalogID)
	if err != nil {
		return nil, err
	}
	return a.catalogSlotInfos(catalogID, slots), nil
}

// CatalogBind binds a slot to a credential, network profile or connection
// of the user's own (the slot's type decides which).
func (a *App) CatalogBind(catalogID, slotUUID, targetID string) error {
	slots, err := a.db.ListCatalogSlots(catalogID)
	if err != nil {
		return err
	}
	var slot *store.CatalogSlot
	for i := range slots {
		if slots[i].UUID == slotUUID {
			slot = &slots[i]
		}
	}
	if slot == nil {
		return fmt.Errorf("no such placeholder in this catalog")
	}
	if _, ok := a.catalogTargetName(slot.Type, targetID); !ok {
		return fmt.Errorf("nothing of that kind with id %q", targetID)
	}
	// A jump slot may name a bastion from the same catalog; a loop is
	// caught by the jump expansion at connect time.
	if err := a.db.SetCatalogBinding(catalogID, slotUUID, slot.Type, targetID); err != nil {
		return err
	}
	_ = a.setOTPSkipped(catalogID, slotUUID, false)
	a.recordAudit("catalog.bind", catalogID, map[string]string{"slot": slot.Name})
	a.rematerialiseCatalogs()
	return nil
}

// CatalogUnbind removes a slot's binding. An external slot then resolves
// through the Bitwarden / Vaultwarden servers registered here; with more
// than one, finding the item needs a probe, which runs in the background
// so the click does not wait on the network.
func (a *App) CatalogUnbind(catalogID, slotUUID string) error {
	if err := a.db.DeleteCatalogBinding(catalogID, slotUUID); err != nil {
		return err
	}
	a.rematerialiseCatalogs()
	if s, err := a.catalogSlot(catalogID, slotUUID); err == nil && s.Type == "cred" && s.Kind == "external" {
		go a.catalogBitwardenChanged()
	}
	return nil
}

// CatalogUseExternal drops this user's own binding of a credential slot
// that the catalog now backs with a Bitwarden / Vaultwarden item, so the
// slot follows the catalog's item. It checks first that one of the
// servers registered here can read the item; when none can, the binding
// stays and the error says why, so the connections never lose their
// credential on the click.
func (a *App) CatalogUseExternal(catalogID, slotUUID string) error {
	s, err := a.catalogSlot(catalogID, slotUUID)
	if err != nil {
		return err
	}
	if s.Type != "cred" || s.Kind != "external" || !strings.EqualFold(s.Backend, catalog.BackendBitwarden) {
		return fmt.Errorf("the catalog does not name a Bitwarden / Vaultwarden item for this placeholder")
	}
	var ref struct {
		CipherID string `json:"cipher_id"`
		Field    string `json:"field"`
	}
	if err := json.Unmarshal([]byte(s.ExternalRefJSON), &ref); err != nil || ref.CipherID == "" {
		return fmt.Errorf("the catalog's item reference is unreadable")
	}
	servers, err := a.db.ListBitwardenServers()
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		return fmt.Errorf("add your team's Bitwarden / Vaultwarden server under Settings -> External secrets first; your own credential stays bound")
	}
	found := false
	var lastErr error
	for _, srv := range servers {
		// The field the connections will read, before anything changes:
		// an item without it must not be put in front of live connects.
		ok, err := a.catalogFieldReadable(srv.ID, ref.CipherID, ref.Field)
		if err != nil {
			lastErr = err
			continue
		}
		if ok {
			found = true
			break
		}
	}
	if !found {
		if lastErr != nil {
			return fmt.Errorf("could not look the item up (%v); your own credential stays bound", lastErr)
		}
		return fmt.Errorf("none of your Bitwarden / Vaultwarden servers has this item with a usable value (no access to its collection, or the field is empty?); your own credential stays bound")
	}
	bs, err := a.db.ListCatalogBindings(catalogID)
	if err != nil {
		return err
	}
	prev := ""
	for _, b := range bs {
		if b.SlotUUID == slotUUID {
			prev = b.TargetID
		}
	}
	if prev == "" {
		return fmt.Errorf("this placeholder is not bound here")
	}
	cat, err := a.db.GetCatalog(catalogID)
	if err != nil {
		return err
	}
	// Only the binding read above: one made meanwhile (another window)
	// is the user's newer choice and stays.
	if ok, err := a.db.DeleteCatalogBindingIf(catalogID, slotUUID, prev); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("the placeholder's binding changed meanwhile; nothing was switched")
	}
	merr := a.rematerialiseCatalog(cat, a.catalogBitwardenProbe)
	// The credential this pass made for the slot, for the item the
	// catalog names now (not one left from an earlier reference).
	made, err := a.db.GetCredential(store.CatalogCredentialID(catalogID, slotUUID))
	if err == nil {
		bw := store.ParseBitwardenRef(made.Config)
		if bw == nil || bw.CipherID != ref.CipherID {
			err = fmt.Errorf("stale")
		} else if ok, perr := a.catalogBitwardenProbe(bw.ServerID, bw.CipherID); perr != nil || !ok {
			// The pass picked a server without asking it (one left
			// registered); it must really hold the item.
			err = fmt.Errorf("item not on the picked server")
		} else if a.bitwarden == nil {
			err = fmt.Errorf("bitwarden not ready")
		} else if _, _, rerr := a.bitwarden.Resolve(store.BitwardenRef{ServerID: bw.ServerID, CipherID: bw.CipherID, Field: bw.Field}); rerr != nil {
			// The field the connections will read (password or private
			// key) must hold something, not only the item exist.
			err = fmt.Errorf("the item has no usable %s: %v", bw.Field, rerr)
		}
	}
	if merr != nil || err != nil {
		// Put the user's binding back, unless they bound something else
		// meanwhile.
		restored, rerr := a.db.SetCatalogBindingIfAbsent(catalogID, slotUUID, "cred", prev)
		if rerr != nil {
			return fmt.Errorf("the catalog's item could not be used, and putting your own credential back failed (%v): bind the placeholder again in Settings -> Catalogs", rerr)
		}
		if rmerr := a.rematerialiseCatalog(cat, nil); rmerr != nil {
			return fmt.Errorf("the catalog's item could not be used, and applying your own credential again failed (%v): open Settings -> Catalogs and bind the placeholder again", rmerr)
		}
		if !restored {
			return fmt.Errorf("the catalog's item could not be used; the credential you bound meanwhile stays")
		}
		if merr != nil {
			return fmt.Errorf("the catalog's item could not be applied (%v); your own credential stays bound", merr)
		}
		if err != nil && err.Error() != "stale" {
			return fmt.Errorf("the catalog's item cannot be used here (%v); your own credential stays bound", err)
		}
		return fmt.Errorf("the item could not be picked (it may sit in more than one of your Bitwarden / Vaultwarden servers); your own credential stays bound")
	}
	a.recordAudit("catalog.use_external", catalogID, map[string]string{"slot": s.Name})
	return nil
}

// Records and their local layer ------------------------------------------

// CatalogRecordInfo is what the editor needs about a catalog row.
type CatalogRecordInfo struct {
	CatalogID   string `json:"catalog_id"`
	CatalogName string `json:"catalog_name"`
	RemoteUUID  string `json:"remote_uuid"`
	Removed     bool   `json:"removed"`
	Skeleton    bool   `json:"skeleton"`
	DocMD       string `json:"doc_md"`
	UpdatedBy   string `json:"updated_by"`
	UpdatedAt   string `json:"updated_at"`
	// Catalog: the record's settings translated to local ids, without
	// the user's layer (the editor's placeholders and "reset to catalog").
	Catalog store.InheritableSettings `json:"catalog"`
	// Layer: the user's local layer (fields set here override Catalog).
	Layer json.RawMessage `json:"layer"`
	// SuggestedAutoStart: a catalog forward the catalog suggests starting
	// automatically (shown, never acted on).
	SuggestedAutoStart bool `json:"suggested_auto_start,omitempty"`
	// SuggestedTunnelAutostart: the same for a tunnel connection.
	SuggestedTunnelAutostart bool `json:"suggested_tunnel_autostart,omitempty"`
	// Record mode (writers): whether this user may change the record,
	// the folder it reaches readers of, the revision and the record as
	// the editor edits it.
	CanWrite bool `json:"can_write"`
	// CanSuggest: the user cannot change the record but may suggest a
	// change to it (PROTOCOL 6.6); the editor then sends a suggestion.
	CanSuggest bool              `json:"can_suggest,omitempty"`
	FolderName string            `json:"folder_name"`
	Rev        int64             `json:"rev"`
	Form       *catalog.EditForm `json:"form,omitempty"`
	// AuthSlot: the credential slot the record's auth_ref names, its own
	// or inherited from its catalog folders ("" = none): the editor tells
	// the user which placeholder their credential stands in for.
	AuthSlot string `json:"auth_slot,omitempty"`
	// Images: the catalog takes icon images (record mode offers the
	// image library).
	Images bool `json:"images,omitempty"`
}

func (a *App) catalogRow(kind, id string) (catID, uuid, state, raw string, err error) {
	table := map[string]string{"folders": "folders", "connections": "connections", "forwards": "port_forwards"}[kind]
	if table == "" {
		return "", "", "", "", fmt.Errorf("unknown record kind %q", kind)
	}
	var c, u sql.NullString
	err = a.db.Conn().QueryRow(`SELECT catalog_id, remote_uuid, catalog_state, catalog_json FROM `+table+` WHERE id = ?`, id).Scan(&c, &u, &state, &raw)
	if err != nil {
		return "", "", "", "", err
	}
	if !c.Valid || !u.Valid {
		return "", "", "", "", fmt.Errorf("not a catalog record")
	}
	return c.String, u.String, state, raw, nil
}

// CatalogRecord describes a catalog row for its editor.
// catalogAuthSlot: the auth_ref the catalog gives a record, read from its
// own catalog_json and then its catalog folders upwards; a slot uuid, or
// "" when the chain sets none (or sets "" on purpose). "" too when the
// user's own layer (My settings) sets auth_ref first on the way up: the
// credential in use is then theirs, not the placeholder's.
func (a *App) catalogAuthSlot(catID, kind, id, raw string) string {
	layers := map[string]bool{}
	ovs, err := a.db.ListCatalogOverrides(catID)
	if err != nil {
		// Unknown whether My settings sets it: offer no switch.
		return ""
	}
	{
		for _, o := range ovs {
			var m map[string]json.RawMessage
			if json.Unmarshal([]byte(o.JSON), &m) == nil {
				if v, ok := m["auth_ref"]; ok && string(v) != "null" {
					layers[o.RemoteUUID] = true
				}
			}
		}
	}
	// A layer applies where materialise applies it: not on a skeleton
	// folder (materialise.go skips layers there).
	layered := func(raw string) bool {
		var r struct {
			UUID   string `json:"uuid"`
			Access string `json:"access"`
		}
		_ = json.Unmarshal([]byte(raw), &r)
		return layers[r.UUID] && r.Access != "skeleton"
	}
	authOf := func(raw string) (string, bool) {
		var rec struct {
			Settings map[string]json.RawMessage `json:"settings"`
		}
		if json.Unmarshal([]byte(raw), &rec) != nil {
			return "", false
		}
		v, ok := rec.Settings["auth_ref"]
		if !ok || string(v) == "null" {
			return "", false
		}
		var ref string
		_ = json.Unmarshal(v, &ref)
		return ref, true
	}
	if layered(raw) {
		return ""
	}
	if ref, ok := authOf(raw); ok {
		return ref
	}
	var parent sql.NullString
	q := `SELECT folder_id FROM connections WHERE id = ?`
	if kind == "folders" {
		q = `SELECT parent_id FROM folders WHERE id = ?`
	}
	if a.db.Conn().QueryRow(q, id).Scan(&parent) != nil {
		return ""
	}
	for i := 0; parent.Valid && parent.String != "" && i < 1000; i++ {
		var next sql.NullString
		var fraw string
		if a.db.Conn().QueryRow(`SELECT parent_id, COALESCE(catalog_json, '') FROM folders WHERE id = ?`, parent.String).Scan(&next, &fraw) != nil || fraw == "" {
			return ""
		}
		if layered(fraw) {
			return ""
		}
		if ref, ok := authOf(fraw); ok {
			return ref
		}
		parent = next
	}
	return ""
}

func (a *App) CatalogRecord(kind, id string) (*CatalogRecordInfo, error) {
	catID, uuid, state, raw, err := a.catalogRow(kind, id)
	if err != nil {
		return nil, err
	}
	cat, err := a.db.GetCatalog(catID)
	if err != nil {
		return nil, err
	}
	info := &CatalogRecordInfo{CatalogID: catID, CatalogName: cat.Name, RemoteUUID: uuid, Removed: state == "removed", Layer: json.RawMessage("{}")}
	var rec struct {
		Settings  json.RawMessage `json:"settings"`
		Access    string          `json:"access"`
		DocMD     *string         `json:"doc_md"`
		UpdatedBy string          `json:"updated_by"`
		UpdatedAt string          `json:"updated_at"`
		AutoStart bool            `json:"auto_start"`
	}
	_ = json.Unmarshal([]byte(raw), &rec)
	info.Skeleton = rec.Access == "skeleton"
	if rec.DocMD != nil {
		info.DocMD = *rec.DocMD
	}
	info.UpdatedBy, info.UpdatedAt = rec.UpdatedBy, rec.UpdatedAt
	info.SuggestedAutoStart = kind == "forwards" && rec.AutoStart
	var s map[string]any
	if json.Unmarshal(rec.Settings, &s) == nil {
		if v, ok := s["tunnel_autostart"].(bool); ok && v {
			info.SuggestedTunnelAutostart = true
		}
	}
	if kind != "forwards" {
		base, err := catalog.BaseSettings(a.db, catID, rec.Settings)
		if err == nil {
			info.Catalog = base
		}
	}
	overrides, _ := a.db.ListCatalogOverrides(catID)
	for _, o := range overrides {
		if o.RemoteUUID == uuid {
			info.Layer = json.RawMessage(o.JSON)
		}
	}
	info.Rev = recordRev(raw)
	if kind != "forwards" {
		info.AuthSlot = a.catalogAuthSlot(catID, kind, id, raw)
	}
	if fid, _, fraw, err := a.db.CatalogFolderOf(kind, id); err == nil {
		info.CanWrite = state == "" && a.catalogRecordEditable(kind, id, fraw) && runtime.GOOS != "android" && runtime.GOOS != "ios"
		// Suggesting goes through the same folder lookup (suggestTarget).
		info.CanSuggest = catalogSuggestable(cat.ProtocolRevision, state, rec.Access, info.CanWrite)
		if f, err := a.db.GetFolder(fid); err == nil {
			info.FolderName = f.Name
		}
	}
	if info.CanSuggest {
		if f, err := catalog.FormOf(a.db, catID, kind, json.RawMessage(raw)); err == nil {
			info.Form = &f
		}
	}
	if info.CanWrite {
		if f, err := catalog.FormOf(a.db, catID, kind, json.RawMessage(raw)); err == nil {
			info.Form = &f
		}
		if c, err := a.catalogClient(cat); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			info.Images = catalogImageLimits(ctx, c) != nil
			cancel()
		}
	}
	return info, nil
}

// CatalogSetLayer replaces a catalog record's local layer (sparse
// InheritableSettings JSON for a folder or connection, {"local_port": n}
// for a forward; "{}" clears it) and materialises.
func (a *App) CatalogSetLayer(kind, id, layerJSON string) error {
	catID, uuid, _, raw, err := a.catalogRow(kind, id)
	if err != nil {
		return err
	}
	if kind == "folders" {
		var rec struct {
			Access string `json:"access"`
		}
		_ = json.Unmarshal([]byte(raw), &rec)
		if rec.Access == "skeleton" {
			return fmt.Errorf("this folder is only an outline of a folder you cannot open; it takes no local settings")
		}
	}
	t := strings.TrimSpace(layerJSON)
	if t == "" {
		t = "{}"
	}
	if kind == "forwards" {
		var l struct {
			LocalPort *uint16 `json:"local_port"`
		}
		if err := json.Unmarshal([]byte(t), &l); err != nil {
			return fmt.Errorf("forward layer: %w", err)
		}
		if l.LocalPort != nil {
			t = fmt.Sprintf(`{"local_port":%d}`, *l.LocalPort)
		} else {
			t = "{}"
		}
	} else {
		var s store.InheritableSettings
		if err := json.Unmarshal([]byte(t), &s); err != nil {
			return fmt.Errorf("local settings: %w", err)
		}
		b, _ := json.Marshal(s)
		t = string(b)
	}
	if kind != "forwards" {
		t = a.keepRecordLayer(catID, uuid, t)
	}
	if err := a.db.SetCatalogOverride(catID, uuid, kind, t); err != nil {
		return err
	}
	a.rematerialiseCatalogs()
	return nil
}

// saveCatalogConnectionEdit routes an edit of a catalog connection's
// settings into its local layer: the fields that differ from the catalog's
// value become the layer. Anything else the edit changes that the catalog
// owns is refused.
func (a *App) saveCatalogConnectionEdit(existing *store.Connection, in store.UpdateConnection) (*store.Connection, error) {
	owned := in.Name != nil && *in.Name != existing.Name ||
		in.Hostname != nil && strings.TrimSpace(*in.Hostname) != existing.Hostname ||
		in.Notes != nil && *in.Notes != existing.Notes ||
		in.Tags != nil && strings.Join(*in.Tags, "\x00") != strings.Join(existing.Tags, "\x00") ||
		in.FolderID != nil && (existing.FolderID == nil || *in.FolderID != *existing.FolderID) || in.ClearFolder ||
		in.Protocol != nil && *in.Protocol != "" && *in.Protocol != existing.Protocol ||
		in.SortOrder != nil && *in.SortOrder != existing.SortOrder
	if owned {
		return nil, errCatalogOwned
	}
	// Local columns go straight through.
	local := store.UpdateConnection{ID: existing.ID, Favorite: in.Favorite, OpenHidden: in.OpenHidden}
	if in.Favorite != nil || in.OpenHidden != nil {
		if _, err := a.db.UpdateConnection(local); err != nil {
			return nil, err
		}
	}
	if in.Overrides != nil {
		catID, uuid, _, raw, err := a.catalogRow("connections", existing.ID)
		if err != nil {
			return nil, err
		}
		var rec struct {
			Settings json.RawMessage `json:"settings"`
		}
		_ = json.Unmarshal([]byte(raw), &rec)
		base, err := catalog.BaseSettings(a.db, catID, rec.Settings)
		if err != nil {
			return nil, err
		}
		layer := catalog.LayerFromEdit(base, *in.Overrides)
		b, _ := json.Marshal(layer)
		if err := a.db.SetCatalogOverride(catID, uuid, "connections", a.keepRecordLayer(catID, uuid, string(b))); err != nil {
			return nil, err
		}
		a.rematerialiseCatalogs()
	}
	return a.db.GetConnection(existing.ID)
}

// updateConnection is every app path's UpdateConnection: a catalog row's
// settings go to its local layer, its owned fields are refused.
func (a *App) updateConnection(in store.UpdateConnection) (*store.Connection, error) {
	defer a.mcpSweepGrants()
	existing, err := a.db.GetConnection(in.ID)
	if err != nil {
		return nil, err
	}
	if existing.CatalogID == nil {
		if in.FolderID != nil && a.isCatalogFolder(*in.FolderID) {
			return nil, errCatalogFolder
		}
		return a.db.UpdateConnection(in)
	}
	if existing.CatalogState == "removed" && (in.Overrides != nil) {
		return nil, fmt.Errorf("this connection left its catalog; keep it as a local connection to change it")
	}
	return a.saveCatalogConnectionEdit(existing, in)
}

// errCatalogFolder: nothing local goes inside a catalog folder.
var errCatalogFolder = errors.New("a catalog folder holds only the catalog's records; put your own connections and folders elsewhere")

func (a *App) isCatalogFolder(id string) bool {
	if id == "" {
		return false
	}
	f, err := a.db.GetFolder(id)
	return err == nil && f.CatalogID != nil
}

func (a *App) isCatalogConnection(id string) bool {
	c, err := a.db.GetConnection(id)
	return err == nil && c.CatalogID != nil
}

// CatalogKeepLocal turns a connection, or a folder with everything below
// it, that left its catalog into local rows.
func (a *App) CatalogKeepLocal(kind, id string) error {
	rt := a.catRT()
	rt.apply.Lock()
	nets := a.adoptedNetworks()
	var err error
	switch kind {
	case "connections":
		err = catalog.KeepConnectionLocal(a.db, id)
	case "folders":
		err = catalog.KeepFolderLocal(a.db, id)
	default:
		err = fmt.Errorf("unknown record kind %q", kind)
	}
	if err == nil {
		a.keepNetworks(nets, nil)
	}
	rt.apply.Unlock()
	if err == nil {
		EventsEmit("catalog_changed", map[string]any{})
	}
	return err
}

// CatalogDeleteRemoved deletes a connection or folder that left its
// catalog.
func (a *App) CatalogDeleteRemoved(kind, id string) error {
	rt := a.catRT()
	rt.apply.Lock()
	err := a.db.DeleteRemovedCatalogRow(kind, id)
	rt.apply.Unlock()
	if err == nil {
		EventsEmit("catalog_changed", map[string]any{})
	}
	return err
}

// ForwardsSetDisabled switches a forward off or on (catalog forwards
// cannot be deleted, only disabled).
func (a *App) ForwardsSetDisabled(id string, disabled bool) error {
	return a.db.SetPortForwardDisabled(id, disabled)
}

// updateCatalogForward applies an edit of a catalog forward: auto start and
// browser mode are the user's own columns, a local port goes to the
// forward's local layer (the published one may be taken here), anything
// else the catalog owns is refused.
func (a *App) updateCatalogForward(cur *store.PortForward, in ForwardUpdateInput) (*store.PortForward, error) {
	sameStr := func(p *string, v *string) bool { return p == nil || (v != nil && *p == *v) }
	sameU16 := func(p *uint16, v *uint16) bool { return p == nil || (v != nil && *p == *v) }
	if !sameStr(in.LocalAddr, cur.LocalAddr) || in.ClearLocalAddr ||
		!sameStr(in.RemoteHost, cur.RemoteHost) || in.ClearRemoteHost ||
		!sameU16(in.RemotePort, cur.RemotePort) || in.ClearRemotePort ||
		(in.Description != nil && *in.Description != cur.Description) {
		return nil, errCatalogOwned
	}
	if in.AutoStart != nil || in.BrowserMode != nil {
		if _, err := a.db.UpdatePortForward(store.UpdatePortForward{ID: cur.ID, AutoStart: in.AutoStart, BrowserMode: in.BrowserMode}); err != nil {
			return nil, err
		}
	}
	if (in.LocalPort != nil && !sameU16(in.LocalPort, cur.LocalPort)) || in.ClearLocalPort {
		layer := "{}"
		if in.LocalPort != nil && !in.ClearLocalPort {
			layer = fmt.Sprintf(`{"local_port":%d}`, *in.LocalPort)
		}
		if err := a.CatalogSetLayer("forwards", cur.ID, layer); err != nil {
			return nil, err
		}
	}
	return a.db.GetPortForward(cur.ID)
}

// errForwardDisabled: a disabled forward starts neither automatically nor
// by hand.
var errForwardDisabled = errors.New("this forward is disabled; enable it first")

// catalogShortError is the one line the frontend shows for a failed pass;
// the full error (with the request URL) stays in the log.
func catalogShortError(err error) string {
	var ae *catalog.APIError
	var ra *catalog.RetryAfterError
	var ue *url.Error
	switch {
	case errors.As(err, &ra):
		return fmt.Sprintf("the catalog server is busy; retrying in %s", ra.Wait.Round(time.Second))
	case errors.As(err, &ae):
		if ae.Message != "" {
			return "the catalog server refused the request: " + ae.Message
		}
		return fmt.Sprintf("the catalog server answered HTTP %d", ae.Status)
	case errors.As(err, &ue):
		if ue.Timeout() {
			return "the catalog server did not answer in time"
		}
		return "cannot reach the catalog server"
	case errors.Is(err, context.DeadlineExceeded):
		return "the sync took too long and was stopped; it will be retried"
	}
	msg := err.Error()
	if len(msg) > 160 {
		msg = msg[:160] + "..."
	}
	return msg
}

// saveCatalogFolderEdit routes an edit of a catalog folder: its settings
// become its local layer (the fields that differ from the catalog's), its
// name, place and order stay the catalog's. A skeleton folder and a
// catalog's root take no settings.
func (a *App) saveCatalogFolderEdit(in FoldersUpdateInput) (*store.Folder, error) {
	f, err := a.db.GetFolder(in.ID)
	if err != nil {
		return nil, err
	}
	if f.RemoteUUID == nil || f.CatalogSkeleton {
		return nil, errCatalogOwned
	}
	if (in.Name != nil && *in.Name != f.Name) || in.ParentID != nil || in.ClearParent ||
		(in.SortOrder != nil && *in.SortOrder != f.SortOrder) {
		return nil, errCatalogOwned
	}
	if in.Settings != nil {
		catID, uuid, state, raw, err := a.catalogRow("folders", f.ID)
		if err != nil {
			return nil, err
		}
		if state == "removed" {
			return nil, fmt.Errorf("this folder left its catalog; keep it as a local folder to change it")
		}
		var rec struct {
			Settings json.RawMessage `json:"settings"`
		}
		_ = json.Unmarshal([]byte(raw), &rec)
		base, err := catalog.BaseSettings(a.db, catID, rec.Settings)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(catalog.LayerFromEdit(base, *in.Settings))
		if err := a.db.SetCatalogOverride(catID, uuid, "folders", a.keepRecordLayer(catID, uuid, string(b))); err != nil {
			return nil, err
		}
		a.rematerialiseCatalogs()
	}
	return a.db.GetFolder(f.ID)
}

// CatalogDeviceName is this app's device name at the catalog (its own
// session in GET /api/v1/sessions), "" when the list has none current.
func (a *App) CatalogDeviceName(catalogID string) (string, error) {
	cat, err := a.db.GetCatalog(catalogID)
	if err != nil {
		return "", err
	}
	c, err := a.catalogClient(cat)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := c.CurrentSession(ctx)
	if err != nil || s == nil {
		return "", err
	}
	return s.DeviceName, nil
}

// CatalogRenameDevice renames this app's device at the catalog (revision
// 31): the name the catalog's web pages list for this machine. The server
// cleans it (control characters, at most 100 characters).
func (a *App) CatalogRenameDevice(catalogID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("the device name cannot be empty")
	}
	cat, err := a.db.GetCatalog(catalogID)
	if err != nil {
		return err
	}
	if cat.ProtocolRevision < catalog.DeviceRenameRevision {
		return fmt.Errorf("this catalog server cannot rename devices (needs protocol revision %d)", catalog.DeviceRenameRevision)
	}
	c, err := a.catalogClient(cat)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := c.CurrentSession(ctx)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("the catalog lists no session of this app; sign in again")
	}
	if err := c.RenameSession(ctx, s.ID, name); err != nil {
		return err
	}
	a.recordAudit("catalog.device_rename", cat.ID, map[string]string{"name": name})
	return nil
}
