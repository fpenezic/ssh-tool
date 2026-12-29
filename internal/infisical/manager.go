package infisical

// Manager owns the runtime lifecycle of every registered Infisical server: it
// logs in (caching the access token in memory), reads a single secret per
// resolve straight from the server, and seals the last-known value of each ref
// on disk so an in-flight connect survives the server being briefly unreachable.
// It is the single seam the app and resolver reach Infisical through - the
// per-request sibling of bitwarden.Manager.
//
// Unlike Bitwarden there is NO client-side crypto and NO full-vault sync:
// Infisical decrypts server-side and returns plaintext, so a resolve is one HTTP
// read. There is also no master password - the only secret is the machine-
// identity API key.
//
// Freshness policy:
//   - every resolve fetches the one secret fresh (fast: a single GET).
//   - if the fetch fails, the sealed per-ref cache is served marked FreshStale
//     so a connect that was working keeps working through a brief outage.
//   - the access token is cached in memory (TTL-aware) and re-fetched on expiry
//     or a 401; Forget() (called on vault lock) drops every token.
//
// No timer polling - reads hang off real events (connect, browse, test login).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/store"
)

// tokenRefreshMargin re-logs in this long before a cached token actually
// expires, so a resolve never races the expiry.
const tokenRefreshMargin = 60 * time.Second

// SecretReader returns a vault secret by account and whether the vault is
// unlocked. Injected so this package doesn't import creds; used to read the
// API-key credential's client secret.
type SecretReader interface {
	Get(account string) (string, bool, error)
	Unlocked() bool
}

// Sealer encrypts/decrypts the on-disk last-known-value cache with the app
// vault, so a stolen cache file is worthless without an unlock.
type Sealer interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// CredentialLookup resolves a server's API-key credential ref to its client id
// and secret. Injected so the manager can log in without importing creds.
type CredentialLookup func(apiKeyRef string) (Credentials, error)

// Freshness describes where a resolved secret came from, for the UI.
type Freshness string

const (
	FreshFetched Freshness = "fetched" // read live from the server
	FreshStale   Freshness = "stale"   // sealed cache used because the server was unreachable
)

// ErrVaultLocked signals the caller to run the unlock gate before retrying.
var ErrVaultLocked = errors.New("infisical: vault is locked")

// errUnauthorized is returned by the client on a 401 so the manager re-logs in.
var errUnauthorized = errors.New("infisical: unauthorized")

// errChanged: the registration was edited (or removed) while a request for it
// was on its way; what came back belongs to the old one.
var errChanged = errors.New("infisical: the server's registration was changed meanwhile, try again")

type tokenState struct {
	token   string
	expires time.Time
	// What it was issued by and for: it is sent nowhere else.
	url, keyRef string
}

// Manager is concurrency-safe.
type Manager struct {
	store   *store.DB
	secrets SecretReader
	sealer  Sealer
	lookup  CredentialLookup
	// newClient builds a Client for a server, optionally tunnelled through its
	// network profile. The app supplies a factory that routes through WireGuard;
	// tests point it at an httptest server. An error (the profile cannot
	// be brought up) fails the call: never a direct dial instead.
	newClient func(ctx context.Context, srv store.InfisicalServer) (*Client, error)
	cacheDir  string

	cacheMu sync.Mutex // the files in cacheDir

	mu sync.Mutex
	// gen counts Forgets: what a request brings back after one is dropped.
	gen    uint64
	tokens map[string]tokenState // serverID -> cached access token
	// alias: a server id not registered here (a credential from another
	// machine) -> the registered server that answered it last.
	alias map[string]string
}

// NewManager wires the manager with a direct-dial client factory. cacheDir holds
// the sealed last-known-value blobs.
func NewManager(db *store.DB, secrets SecretReader, sealer Sealer, lookup CredentialLookup, cacheDir string) *Manager {
	return NewManagerWithClient(db, secrets, sealer, lookup, func(_ context.Context, srv store.InfisicalServer) (*Client, error) {
		return NewClient(srv.ServerURL), nil
	}, cacheDir)
}

// NewManagerWithClient is NewManager with a caller-supplied client factory, so
// the app can route traffic through a server's WireGuard profile (and tests can
// point at an httptest server).
func NewManagerWithClient(db *store.DB, secrets SecretReader, sealer Sealer, lookup CredentialLookup, newClient func(ctx context.Context, srv store.InfisicalServer) (*Client, error), cacheDir string) *Manager {
	return &Manager{
		store:     db,
		secrets:   secrets,
		sealer:    sealer,
		lookup:    lookup,
		newClient: newClient,
		cacheDir:  cacheDir,
		tokens:    make(map[string]tokenState),
	}
}

// Forget drops every cached access token (called when the app vault locks).
func (m *Manager) Forget() {
	m.mu.Lock()
	m.tokens = make(map[string]tokenState)
	m.gen++
	m.mu.Unlock()
}

func (m *Manager) generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen
}

// current says why a request started at gen for srv must not go on: the vault
// was locked since, or the registration is another one now.
func (m *Manager) current(gen uint64, srv store.InfisicalServer) error {
	if m.generation() != gen || !m.secrets.Unlocked() {
		return ErrVaultLocked
	}
	now, err := m.store.GetInfisicalServer(srv.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errChanged
		}
		return err
	}
	if now.ServerURL != srv.ServerURL || now.APIKeyRef != srv.APIKeyRef || now.NetworkProfileID != srv.NetworkProfileID {
		return errChanged
	}
	return nil
}

// Resolve reads the secret for a credential reference straight from the server,
// falling back to the sealed last-known value if the server is unreachable.
func (m *Manager) Resolve(ref store.InfisicalRef) (secret string, fresh Freshness, err error) {
	return m.ResolveCtx(context.Background(), ref)
}

// ResolveCtx is Resolve for a connect: ctx tells the dialer who needs the
// secret (a VPN on the way may ask, or not, by that).
func (m *Manager) ResolveCtx(ctx context.Context, ref store.InfisicalRef) (secret string, fresh Freshness, err error) {
	if !m.secrets.Unlocked() {
		return "", "", ErrVaultLocked
	}
	gen := m.generation()
	path := ref.SecretPath
	if path == "" {
		path = "/"
	}
	var val string
	var ferr error
	srv, err := m.store.GetInfisicalServer(ref.ServerID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", fmt.Errorf("infisical: server %s: %w", ref.ServerID, err)
	}
	if err != nil {
		// Server registrations are per machine and do not travel with
		// profile sync, but credentials do: a credential made on another
		// machine names that machine's server id. Ask the servers
		// registered here; the credential is not rewritten (that would
		// break it on the machine it came from).
		srv, val, ferr = m.fetchFromAnyServer(ctx, ref, path)
	} else {
		val, ferr = m.fetchSecret(ctx, *srv, ref.ProjectID, ref.Environment, path, ref.Key)
	}
	if ferr != nil {
		// ErrVaultLocked also means "this server's key is not stored here":
		// only a lock, or an edit of the server that was asked, stops it.
		if m.generation() != gen || !m.secrets.Unlocked() || errors.Is(ferr, errChanged) {
			return "", "", ferr
		}
		if cached, cerr := m.readCache(ref); cerr == nil {
			return cached, FreshStale, nil
		}
		return "", "", ferr
	}
	if err := m.current(gen, *srv); err != nil {
		return "", "", err
	}
	// Best-effort seal for the next outage.
	_ = m.writeCache(ref, srv.ID, val, func() error { return m.current(gen, *srv) })
	_ = m.store.TouchInfisicalUsed(srv.ID, time.Now().Unix())
	return val, FreshFetched, nil
}

// fetchFromAnyServer reads a reference whose server id is not registered
// on this machine from the registered servers: the one that answered it
// last first, then the rest in list order; the first that returns the
// secret wins and is remembered.
func (m *Manager) fetchFromAnyServer(ctx context.Context, ref store.InfisicalRef, path string) (*store.InfisicalServer, string, error) {
	servers, err := m.store.ListInfisicalServers()
	if err != nil {
		return nil, "", err
	}
	if len(servers) == 0 {
		return nil, "", errors.New("infisical: no Infisical server is registered on this machine (Settings - External secrets)")
	}
	m.mu.Lock()
	prev := m.alias[ref.ServerID]
	m.mu.Unlock()
	for i, s := range servers {
		if s.ID == prev && i > 0 {
			// To the front, the rest keeping their list order.
			copy(servers[1:i+1], servers[0:i])
			servers[0] = s
			break
		}
	}
	var lastErr error
	for i := range servers {
		val, err := m.fetchSecret(ctx, servers[i], ref.ProjectID, ref.Environment, path, ref.Key)
		if err != nil {
			// ErrVaultLocked also means "this one's unlock secret is not
			// stored": only a vault that really locked stops the search.
			if errors.Is(err, ErrVaultLocked) && !m.secrets.Unlocked() {
				return nil, "", err // locked meanwhile: not a reason to ask the next server
			}
			if errors.Is(err, errChanged) {
				if servers[i].ID == prev {
					return nil, "", err // the cached value is this one's
				}
				err = fmt.Errorf("%s was changed meanwhile", servers[i].Name)
			}
			lastErr = err
			continue
		}
		m.mu.Lock()
		if m.alias == nil {
			m.alias = map[string]string{}
		}
		m.alias[ref.ServerID] = servers[i].ID
		m.mu.Unlock()
		return &servers[i], val, nil
	}
	return nil, "", fmt.Errorf("infisical: the secret's server is not registered on this machine, and no registered server returned it: %w", lastErr)
}

// TestLogin verifies a server's API key logs in (used by the Settings button).
func (m *Manager) TestLogin(serverID string) error {
	ctx := context.Background()
	if !m.secrets.Unlocked() {
		return ErrVaultLocked
	}
	srv, err := m.store.GetInfisicalServer(serverID)
	if err != nil {
		return err
	}
	// Force a fresh login (ignore any cached token).
	m.mu.Lock()
	delete(m.tokens, serverID)
	m.mu.Unlock()
	_, err = m.token(ctx, *srv)
	return err
}

// Browse returns the project/environment/secret tree for the picker. It lists
// each environment's secrets recursively so nested folders appear (subject to
// server-version quirks; see ListSecrets).
func (m *Manager) Browse(serverID string) ([]GroupInfo, error) {
	ctx := context.Background()
	if !m.secrets.Unlocked() {
		return nil, ErrVaultLocked
	}
	srv, err := m.store.GetInfisicalServer(serverID)
	if err != nil {
		return nil, err
	}
	token, err := m.token(ctx, *srv)
	if err != nil {
		return nil, err
	}
	cl, err := m.newClient(ctx, *srv)
	if err != nil {
		return nil, err
	}
	projects, err := m.listProjectsRetry(ctx, cl, *srv, token)
	if err != nil {
		return nil, err
	}
	out := make([]GroupInfo, 0, len(projects))
	for _, p := range projects {
		g := GroupInfo{ProjectID: p.ID, Name: p.Name}
		for _, env := range p.Environments {
			secrets, serr := m.listSecretsRetry(ctx, cl, *srv, token, p.ID, env.Slug, "/")
			if errors.Is(serr, errChanged) || errors.Is(serr, ErrVaultLocked) {
				return nil, serr
			}
			if serr != nil {
				// A project the identity can list but not read secrets in: show
				// the environment empty rather than failing the whole browse.
				g.Environments = append(g.Environments, EnvInfo{Name: env.Name, Slug: env.Slug})
				continue
			}
			g.Environments = append(g.Environments, EnvInfo{
				Name:    env.Name,
				Slug:    env.Slug,
				Entries: buildEnvEntries("/", secrets),
			})
		}
		out = append(out, g)
	}
	return out, nil
}

// DeleteCache removes a server's sealed last-known-value blobs and drops its
// token.
func (m *Manager) DeleteCache(serverID string) {
	m.mu.Lock()
	delete(m.tokens, serverID)
	m.mu.Unlock()
	// Every file of this server, and those it answered under the id another
	// machine knows it by (cachePath).
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	entries, err := os.ReadDir(m.cacheDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), serverID+"-") || strings.HasSuffix(e.Name(), "."+serverID+".sealed") {
			_ = os.Remove(filepath.Join(m.cacheDir, e.Name()))
		}
	}
}

// fetchSecret reads one secret, retrying once after a re-login on 401.
func (m *Manager) fetchSecret(ctx context.Context, srv store.InfisicalServer, projectID, env, path, key string) (string, error) {
	gen := m.generation()
	token, err := m.token(ctx, srv)
	if err != nil {
		return "", err
	}
	cl, err := m.newClient(ctx, srv)
	if err != nil {
		return "", err
	}
	if err := m.current(gen, srv); err != nil { // the VPN on the way may have taken a while
		return "", err
	}
	val, err := cl.ReadSecret(token, projectID, env, path, key)
	if errors.Is(err, errUnauthorized) {
		if token, err = m.relogin(ctx, srv); err != nil {
			return "", err
		}
		val, err = cl.ReadSecret(token, projectID, env, path, key)
	}
	return val, err
}

func (m *Manager) listProjectsRetry(ctx context.Context, cl *Client, srv store.InfisicalServer, token string) ([]project, error) {
	projects, err := cl.ListProjects(token)
	if errors.Is(err, errUnauthorized) {
		if token, err = m.relogin(ctx, srv); err != nil {
			return nil, err
		}
		projects, err = cl.ListProjects(token)
	}
	return projects, err
}

func (m *Manager) listSecretsRetry(ctx context.Context, cl *Client, srv store.InfisicalServer, token, projectID, env, path string) ([]rawSecret, error) {
	secrets, err := cl.ListSecrets(token, projectID, env, path, true)
	if errors.Is(err, errUnauthorized) {
		if token, err = m.relogin(ctx, srv); err != nil {
			return nil, err
		}
		secrets, err = cl.ListSecrets(token, projectID, env, path, true)
	}
	return secrets, err
}

// token returns a valid access token for a server, logging in (and caching) when
// none is held or the cached one is near expiry.
func (m *Manager) token(ctx context.Context, srv store.InfisicalServer) (string, error) {
	m.mu.Lock()
	if ts, ok := m.tokens[srv.ID]; ok && ts.url == srv.ServerURL && ts.keyRef == srv.APIKeyRef && time.Until(ts.expires) > tokenRefreshMargin {
		tok := ts.token
		m.mu.Unlock()
		return tok, nil
	}
	m.mu.Unlock()
	return m.relogin(ctx, srv)
}

// relogin performs a fresh login and caches the token with its expiry.
func (m *Manager) relogin(ctx context.Context, srv store.InfisicalServer) (string, error) {
	gen := m.generation()
	// Without a key there is nothing to bring a VPN up for.
	if _, err := m.lookup(srv.APIKeyRef); err != nil {
		return "", err
	}
	cl, err := m.newClient(ctx, srv)
	if err != nil {
		return "", err
	}
	creds, err := m.lookup(srv.APIKeyRef) // that may have taken a while
	if err != nil {
		return "", err
	}
	// After the key was read: it may already be the one of an edited server.
	if err := m.current(gen, srv); err != nil {
		return "", err
	}
	tok, expiresIn, err := cl.Login(creds)
	if err != nil {
		return "", err
	}
	if err := m.current(gen, srv); err != nil {
		return "", err
	}
	ttl := time.Duration(expiresIn) * time.Second
	if ttl <= 0 {
		ttl = 30 * time.Minute // defensive default when the server omits expiresIn
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen != gen {
		return "", ErrVaultLocked
	}
	m.tokens[srv.ID] = tokenState{token: tok, expires: time.Now().Add(ttl), url: srv.ServerURL, keyRef: srv.APIKeyRef}
	return tok, nil
}

// ---- last-known-value cache (sealed) ----

// cachePath is the file of a ref's last value. A server that answers for an id
// it does not have here (another machine's) is named at the end.
func (m *Manager) cachePath(ref store.InfisicalRef, answeredBy string) string {
	h := sha256.Sum256([]byte(ref.ProjectID + "\x00" + ref.Environment + "\x00" + normPath(ref.SecretPath) + "\x00" + ref.Key))
	by := ""
	if answeredBy != ref.ServerID {
		by = "." + answeredBy
	}
	return filepath.Join(m.cacheDir, ref.ServerID+"-"+hex.EncodeToString(h[:8])+by+".sealed")
}

// answeredFiles are the files of a ref that another server answered.
func (m *Manager) answeredFiles(ref store.InfisicalRef) []string {
	entries, err := os.ReadDir(m.cacheDir)
	if err != nil {
		return nil
	}
	prefix := strings.TrimSuffix(filepath.Base(m.cachePath(ref, ref.ServerID)), "sealed") // "<id>-<hash>."
	var out []string
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, prefix) && n != prefix+"sealed" && strings.HasSuffix(n, ".sealed") {
			out = append(out, filepath.Join(m.cacheDir, n))
		}
	}
	return out
}

func (m *Manager) readCache(ref store.InfisicalRef) (string, error) {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	path := m.cachePath(ref, ref.ServerID)
	var newest time.Time
	// The newest, should an older one have outlived its replacement.
	for _, p := range append(m.answeredFiles(ref), path) {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(newest) {
			path, newest = p, st.ModTime()
		}
	}
	sealed, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	plain, err := m.sealer.Open(sealed)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// writeCache keeps value as the ref's last one, unless still says that the
// server's registration is another one by now: DeleteCache takes the same lock
// after an edit, so nothing of the old server comes back behind it.
func (m *Manager) writeCache(ref store.InfisicalRef, answeredBy, value string, still func() error) error {
	if err := os.MkdirAll(m.cacheDir, 0o700); err != nil {
		return err
	}
	sealed, err := m.sealer.Seal([]byte(value))
	if err != nil {
		return err
	}
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if err := still(); err != nil {
		return err
	}
	// The last value stays until the new one is on disk.
	path := m.cachePath(ref, answeredBy)
	if err := os.WriteFile(path+".new", sealed, 0o600); err != nil {
		_ = os.Remove(path + ".new")
		return err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return err
	}
	// One value per ref, whoever answered before.
	for _, p := range append(m.answeredFiles(ref), m.cachePath(ref, ref.ServerID)) {
		if p != path {
			_ = os.Remove(p)
		}
	}
	return nil
}
