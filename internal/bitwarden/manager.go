package bitwarden

// Manager owns the runtime lifecycle of every registered Bitwarden server: it
// logs in + syncs (pulling the encrypted vault over HTTP), caches the sync blob
// SEALED with the app vault on disk, holds the DECRYPTED vault in memory, and
// wipes that memory when the app vault locks. It is the single seam the app and
// resolver reach Bitwarden through - the HTTP sibling of keepass.Manager.
//
// Freshness policy (identical to keepass):
//   - fetch-on-unlock: the first resolve after an unlock pulls fresh.
//   - fetch-on-connect-if-stale: an open older than staleAfter re-syncs before
//     returning a secret, so a teammate's just-added org item is seen without a
//     manual step. If the server is unreachable the cached copy is used and the
//     caller is told (FreshStale).
//   - manual Sync: forces a re-fetch regardless of age.
//
// No timer polling - checks hang off real events (unlock, connect, explicit
// sync).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ssh-tool/internal/store"
)

// staleAfter is how old an in-memory open may be before a connect triggers a
// re-sync. Matches keepass.
const staleAfter = 5 * time.Minute

// SecretReader returns a vault secret by account and whether the vault is
// unlocked. Injected so this package doesn't import creds. Also used to read the
// per-server master password and the API-key credential's secret.
type SecretReader interface {
	Get(account string) (string, bool, error)
	Unlocked() bool
}

// Sealer encrypts/decrypts the on-disk sync cache with the app vault, so a
// stolen cache file is worthless without an unlock. Injected for the same
// reason as SecretReader.
type Sealer interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// Freshness describes where a resolved secret came from, for the UI.
type Freshness string

const (
	FreshFetched Freshness = "fetched" // just synced from the server
	FreshCached  Freshness = "cached"  // cache within staleAfter, no re-sync
	FreshStale   Freshness = "stale"   // cache used because the server was unreachable
	FreshUnsaved Freshness = "unsaved" // Sync only: fetched, the offline copy could not be stored
)

// ErrVaultLocked signals the caller to run the unlock gate before retrying.
var ErrVaultLocked = errors.New("bitwarden: vault is locked")

// CredentialLookup resolves a server's API-key credential ref to its client id
// and secret. Injected so the manager can log in without importing creds.
type CredentialLookup func(apiKeyRef string) (Credentials, error)

// Syncer logs in and pulls a server's vault, returning the raw sync JSON. It is
// given the whole server row so a production implementation can route the HTTP
// through the server's network profile. Injected so tests can supply a fake
// without a live server.
type Syncer interface {
	Sync(ctx context.Context, srv store.BitwardenServer, creds Credentials) ([]byte, error)
}

// httpSyncer is the production Syncer backed by the HTTP Client, with no tunnel
// (direct dial). The app replaces it with a profile-aware syncer via
// NewManagerWithSyncer.
type httpSyncer struct{}

func (httpSyncer) Sync(_ context.Context, srv store.BitwardenServer, creds Credentials) ([]byte, error) {
	return NewClient(srv.ServerURL).LoginAndSync(creds)
}

type openState struct {
	vault    *Vault
	openedAt time.Time
	fresh    Freshness
	syncErr  error // why fresh is FreshStale
	unsaved  bool  // fetched, but the copy on disk could not be replaced
}

// Manager is concurrency-safe.
type Manager struct {
	store    *store.DB
	secrets  SecretReader
	sealer   Sealer
	lookup   CredentialLookup
	syncer   Syncer
	cacheDir string

	mu   sync.Mutex
	open map[string]*openState // serverID -> decrypted state
	// opening serialises the open of one server (sync, KDF) without m.mu,
	// so other servers and Forget never wait on the network. gen counts
	// Forgets: an open that started before one is not stored.
	opening map[string]*sync.Mutex
	gen     uint64
	// srvGen counts DeleteCache per server, so dropping one server's
	// cache does not cancel another server's open.
	srvGen map[string]uint64
}

// current reports that neither a Forget nor this server's DeleteCache
// ran since gen / sgen were read. Caller holds m.mu.
func (m *Manager) current(id string, gen, sgen uint64) bool {
	return m.gen == gen && m.srvGen[id] == sgen
}

// serverLock is the open lock of one server.
func (m *Manager) serverLock(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.opening == nil {
		m.opening = map[string]*sync.Mutex{}
	}
	l := m.opening[id]
	if l == nil {
		l = &sync.Mutex{}
		m.opening[id] = l
	}
	return l
}

// NewManager wires the manager with a direct-dial HTTP syncer. cacheDir holds
// the sealed sync blobs.
func NewManager(db *store.DB, secrets SecretReader, sealer Sealer, lookup CredentialLookup, cacheDir string) *Manager {
	return newManager(db, secrets, sealer, lookup, httpSyncer{}, cacheDir)
}

// NewManagerWithSyncer is NewManager with a caller-supplied Syncer, so the app
// can route sync traffic through a server's WireGuard profile.
func NewManagerWithSyncer(db *store.DB, secrets SecretReader, sealer Sealer, lookup CredentialLookup, syncer Syncer, cacheDir string) *Manager {
	return newManager(db, secrets, sealer, lookup, syncer, cacheDir)
}

// newManager is the injectable constructor (tests supply a fake Syncer).
func newManager(db *store.DB, secrets SecretReader, sealer Sealer, lookup CredentialLookup, syncer Syncer, cacheDir string) *Manager {
	return &Manager{
		store:    db,
		secrets:  secrets,
		sealer:   sealer,
		lookup:   lookup,
		syncer:   syncer,
		cacheDir: cacheDir,
		open:     make(map[string]*openState),
	}
}

// Forget drops every decrypted vault (called when the app vault locks) and
// zeroes key material.
func (m *Manager) Forget() {
	m.mu.Lock()
	for _, st := range m.open {
		st.vault.Forget()
	}
	m.open = make(map[string]*openState)
	m.gen++
	m.mu.Unlock()
}

// Resolve returns the secret for a credential reference, syncing/refreshing as
// needed. The returned Freshness lets the caller surface where it came from.
func (m *Manager) Resolve(ref store.BitwardenRef) (secret string, fresh Freshness, err error) {
	return m.ResolveCtx(context.Background(), ref)
}

// ResolveCtx is Resolve for a connect: ctx tells the dialer who needs the
// secret (a VPN on the way may ask, or not, by that).
func (m *Manager) ResolveCtx(ctx context.Context, ref store.BitwardenRef) (secret string, fresh Freshness, err error) {
	err = whileOpen(func() (err error) {
		secret, fresh, err = m.resolveOnce(ctx, ref)
		return err
	})
	return secret, fresh, err
}

// whileOpen runs do again when a sync put a newer copy in the place of the one
// it was reading.
func whileOpen(do func() error) error {
	for try := 0; ; try++ {
		if err := do(); try == 3 || !errors.Is(err, errForgotten) {
			return err
		}
	}
}

func (m *Manager) resolveOnce(ctx context.Context, ref store.BitwardenRef) (secret string, fresh Freshness, err error) {
	if !m.secrets.Unlocked() {
		return "", "", ErrVaultLocked
	}
	var st *openState
	srv, err := m.store.GetBitwardenServer(ref.ServerID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", fmt.Errorf("bitwarden: server %s: %w", ref.ServerID, err)
	}
	if err != nil {
		// Server registrations are per machine and do not travel with
		// profile sync, but credentials do: a credential made on another
		// machine names that machine's server id. Use the registered
		// server here that holds the item. The credential is not
		// rewritten (that would break it on the machine it came from).
		// Its open state comes back too, so the freshness of that open
		// (fetched, stale cache) reaches the caller.
		if st, err = m.serverHolding(ctx, ref.CipherID); err != nil {
			return "", "", err
		}
	} else if st, err = m.ensureOpen(ctx, *srv, false); err != nil {
		return "", "", err
	}
	sec, err := st.vault.Resolve(ref.CipherID, ref.Field)
	if err != nil {
		return "", st.fresh, err
	}
	return sec, st.fresh, nil
}

// serverHolding finds the registered server whose vault holds a cipher,
// for a reference whose server id is not registered on this machine.
// Several servers holding it: the first in list order.
func (m *Manager) serverHolding(ctx context.Context, cipherID string) (*openState, error) {
	servers, err := m.store.ListBitwardenServers()
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, errors.New("bitwarden: no Bitwarden / Vaultwarden server is registered on this machine (Settings - External secrets)")
	}
	var lastErr error
	for i := range servers {
		st, err := m.ensureOpen(ctx, servers[i], false)
		if err != nil {
			// ErrVaultLocked also means "this one's unlock secret is not
			// stored": only a vault that really locked stops the search.
			if errors.Is(err, ErrVaultLocked) && !m.secrets.Unlocked() {
				return nil, err // locked meanwhile: not a reason to open the next one
			}
			lastErr = err
			continue
		}
		if st.vault.findCipher(cipherID) != nil {
			return st, nil
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("bitwarden: the item's server is not registered on this machine and a registered one could not be read: %w", lastErr)
	}
	return nil, fmt.Errorf("bitwarden: the item's server is not registered on this machine, and no registered server holds it: %w", ErrCipherNotFound)
}

// KeptCopyError is a sync the server refused while the copy from the last one
// is open and in use. The picker knows it by the start of its text, which no
// other error here has: what follows is the server's own.
type KeptCopyError struct{ Refused *RefusedError }

func (e *KeptCopyError) Error() string {
	return "Not synced, the copy from the last sync stays in use: " + e.Refused.Error()
}

func (e *KeptCopyError) Unwrap() error { return e.Refused }

// Sync forces a re-login + re-sync of one server, ignoring staleness.
func (m *Manager) Sync(serverID string) (Freshness, error) {
	ctx := context.Background()
	if !m.secrets.Unlocked() {
		return "", ErrVaultLocked
	}
	srv, err := m.store.GetBitwardenServer(serverID)
	if err != nil {
		return "", err
	}
	st, err := m.ensureOpen(ctx, *srv, true)
	if err != nil {
		return "", err
	}
	// Reached and refused is not "unreachable": the copy in use stays old
	// until something is changed, so the one who asked for a sync is told.
	var ref *RefusedError
	if st.fresh == FreshStale && errors.As(st.syncErr, &ref) {
		return "", &KeptCopyError{Refused: ref}
	}
	if st.fresh == FreshFetched && st.unsaved {
		return FreshUnsaved, nil
	}
	return st.fresh, nil
}

// Browse opens (if needed) and returns the org/collection/item tree for the
// picker.
func (m *Manager) Browse(serverID string) (tree []GroupInfo, err error) {
	err = whileOpen(func() (err error) {
		tree, err = m.browseOnce(serverID)
		return err
	})
	return tree, err
}

func (m *Manager) browseOnce(serverID string) ([]GroupInfo, error) {
	ctx := context.Background()
	if !m.secrets.Unlocked() {
		return nil, ErrVaultLocked
	}
	srv, err := m.store.GetBitwardenServer(serverID)
	if err != nil {
		return nil, err
	}
	st, err := m.ensureOpen(ctx, *srv, false)
	if err != nil {
		return nil, err
	}
	return st.vault.Browse()
}

// DeleteCache removes a server's sealed cache and drops any open state.
func (m *Manager) DeleteCache(serverID string) {
	// Under m.mu, as the write is: an answer on its way cannot put the file back.
	m.mu.Lock()
	_ = os.Remove(m.cachePath(serverID))
	if st, ok := m.open[serverID]; ok {
		st.vault.Forget()
		delete(m.open, serverID)
	}
	if m.srvGen == nil {
		m.srvGen = map[string]uint64{}
	}
	m.srvGen[serverID]++
	m.mu.Unlock()
}

// ensureOpen returns a decrypted vault, syncing per the freshness policy.
// force=true always re-syncs (manual sync). The state is the caller's own copy:
// another caller's look at the same vault must not change how fresh this one
// was, nor hide why its sync failed.
func (m *Manager) ensureOpen(ctx context.Context, srv store.BitwardenServer, force bool) (*openState, error) {
	// The sync (HTTP, maybe through a tunnel) and the KDF run under this
	// server's lock only; m.mu is taken for the map.
	lk := m.serverLock(srv.ID)
	// Held while a VPN question of another caller stands: a Cancel ends the
	// wait, the caller's timeout does not, as it does not end the question.
	gone := ctx.Done()
	for !lk.TryLock() {
		select {
		case <-gone:
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}
			gone = nil
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer lk.Unlock()

	m.mu.Lock()
	cur, have := m.open[srv.ID]
	gen, sgen := m.gen, m.srvGen[srv.ID]
	if have && !force && time.Since(cur.openedAt) < staleAfter {
		if cur.fresh != FreshStale { // that it stays until the server answers
			cur.fresh = FreshCached
		}
		st := *cur
		m.mu.Unlock()
		return &st, nil
	}
	m.mu.Unlock()

	// The registration as it is now: the caller read it before it waited for
	// this server's lock, and the address may have been changed meanwhile.
	now, err := m.store.GetBitwardenServer(srv.ID)
	if err != nil {
		return nil, err
	}
	srv = *now

	got, err := m.loadSync(ctx, srv)
	if err == nil && have && got.fresh == FreshStale {
		// The open vault is never older than the file, and newer when its
		// copy could not be stored. The next look waits as after any open.
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.current(srv.ID, gen, sgen) {
			return nil, ErrVaultLocked
		}
		cur.openedAt = lookedAt(got.syncErr)
		cur.fresh, cur.syncErr = FreshStale, got.syncErr
		st := *cur
		return &st, nil
	}
	if err != nil {
		// Re-sync failed but we still hold a decrypted copy: keep serving it
		// marked stale rather than breaking an in-flight connect.
		if have {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.current(srv.ID, gen, sgen) {
				cur.fresh, cur.syncErr = FreshStale, err
				st := *cur
				return &st, nil
			}
			return nil, ErrVaultLocked
		}
		return nil, err
	}

	if srv.MasterRef == "" {
		// Unlocking would not help: there is nothing to unlock with.
		return nil, fmt.Errorf("bitwarden: no master password saved for %s", srv.Name)
	}
	master, ok, err := m.secrets.Get(srv.MasterRef)
	if err != nil {
		return nil, fmt.Errorf("bitwarden: read master from vault: %w", err)
	}
	if !ok {
		if m.secrets.Unlocked() {
			return nil, fmt.Errorf("bitwarden: the master password of %s is not stored on this machine; set it under Settings - External secrets", srv.Name)
		}
		return nil, ErrVaultLocked
	}

	v, err := OpenVault(got.raw, master)
	if err != nil {
		return nil, err
	}
	// Sealed before m.mu is taken: the sealer has the app vault's own lock.
	var sealed []byte
	var keepErr error
	if got.fresh == FreshFetched {
		sealed, keepErr = m.sealer.Seal(got.raw)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.current(srv.ID, gen, sgen) {
		// The vault was locked (or the cache deleted) meanwhile: do not
		// bring the keys back.
		v.Forget()
		return nil, ErrVaultLocked
	}
	// Only now does the answer replace the copy on disk: it could be read, and
	// it is from the server this registration still names.
	// A copy that could not be stored (a full disk) is no reason to refuse the
	// login it was fetched for; the hash stays too, so the next sync tries again.
	if keepErr == nil && got.fresh == FreshFetched {
		keepErr = m.writeCache(srv.ID, sealed)
	}
	if keepErr != nil {
		log.Printf("bitwarden: the offline copy of %s was not updated: %v", srv.ID, keepErr)
	} else if got.hash != "" {
		_ = m.store.TouchBitwardenSync(srv.ID, time.Now().Unix(), got.hash)
	}
	if old, ok := m.open[srv.ID]; ok {
		old.vault.Forget()
	}
	st := &openState{vault: v, openedAt: lookedAt(got.syncErr), fresh: got.fresh, syncErr: got.syncErr, unsaved: keepErr != nil}
	m.open[srv.ID] = st
	out := *st
	return &out, nil
}

// lookedAt is the time to note for a copy after a sync that ended with err, so
// that the next look comes when it should.
func lookedAt(err error) time.Time {
	if again, ok := notTried(err); ok {
		return time.Now().Add(again - staleAfter)
	}
	return time.Now()
}

// notTried: the server was not asked, because the one who needed it was not
// allowed to (a VPN that stays down) or gave up. The copy is then no fresher
// than before: the next one to need it asks, after the time the error names.
func notTried(err error) (time.Duration, bool) {
	if errors.Is(err, context.Canceled) {
		return 0, true
	}
	var n interface {
		RetryAfter() (time.Duration, bool)
	}
	if errors.As(err, &n) {
		return n.RetryAfter()
	}
	return 0, false
}

// loaded is what loadSync found.
type loaded struct {
	raw     []byte
	fresh   Freshness
	hash    string // of the server's answer; empty when it gave none
	syncErr error  // why fresh is FreshStale
}

// loadSync returns the sync JSON and its freshness. It syncs from the server
// (comparing a content hash to skip re-decrypt when unchanged), falling back to
// the sealed on-disk cache when that fails. It writes nothing: the caller
// stores the answer once it could be opened.
func (m *Manager) loadSync(ctx context.Context, srv store.BitwardenServer) (loaded, error) {
	creds, err := m.lookup(srv.APIKeyRef)
	if err != nil {
		if cached, cerr := m.readCache(srv.ID); cerr == nil {
			return loaded{raw: cached, fresh: FreshStale, syncErr: err}, nil
		}
		return loaded{}, fmt.Errorf("bitwarden: api key unavailable and no cache: %w", err)
	}

	raw, err := m.syncer.Sync(ctx, srv, creds)
	if err != nil {
		if cached, cerr := m.readCache(srv.ID); cerr == nil {
			return loaded{raw: cached, fresh: FreshStale, syncErr: err}, nil
		}
		return loaded{}, fmt.Errorf("bitwarden: sync %s and no cache: %w", srv.Name, err)
	}

	hash := hashHex(raw)
	if hash == srv.LastHash {
		// Unchanged: the copy on disk is this answer already. Compared, not
		// taken for granted: the file and the hash are two writes, and the
		// second may have failed.
		if cached, cerr := m.readCache(srv.ID); cerr == nil && hashHex(cached) == hash {
			return loaded{raw: cached, fresh: FreshCached, hash: hash}, nil
		}
	}
	return loaded{raw: raw, fresh: FreshFetched, hash: hash}, nil
}

func (m *Manager) cachePath(serverID string) string {
	return filepath.Join(m.cacheDir, serverID+".json.sealed")
}

func (m *Manager) readCache(serverID string) ([]byte, error) {
	sealed, err := os.ReadFile(m.cachePath(serverID))
	if err != nil {
		return nil, err
	}
	return m.sealer.Open(sealed)
}

// writeCache replaces a server's sealed copy in one step, so a write that
// fails halfway leaves the previous one.
func (m *Manager) writeCache(serverID string, sealed []byte) error {
	if err := os.MkdirAll(m.cacheDir, 0o700); err != nil {
		return fmt.Errorf("bitwarden: cache dir: %w", err)
	}
	path := m.cachePath(serverID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("bitwarden: write cache: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("bitwarden: write cache: %w", err)
	}
	return nil
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
