package keepass

// Manager owns the runtime lifecycle of every registered KeePass database: it
// fetches remote .kdbx files (with conditional GET so an unchanged file isn't
// re-downloaded), caches the ENCRYPTED bytes on disk, holds the DECRYPTED tree
// in memory, and wipes that memory when the vault locks. It is the single seam
// the app and resolver reach KeePass through.
//
// Freshness policy (the whole point of the remote-fetch design):
//   - fetch-on-unlock: the first open after an unlock pulls fresh.
//   - fetch-on-connect-if-stale: an open older than staleAfter re-checks the
//     remote before returning a secret, so a colleague's just-added entry is
//     seen without a manual step. If the remote is unreachable the cached copy
//     is used and the caller is told (Stale/Offline on the returned status).
//   - manual Refresh: forces a re-fetch regardless of age.
//
// It deliberately does NOT poll on a timer - checks hang off real events
// (unlock, connect, explicit refresh), never a background clock.

import (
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
// remote freshness re-check. Local databases are never stale (the file IS the
// source). Chosen to be long enough that a burst of connects doesn't hammer the
// remote, short enough that a change made minutes ago is picked up.
const staleAfter = 5 * time.Minute

// Fetcher pulls a remote .kdbx. Implementations wrap the WebDAV / SFTP
// transports. etagIn is the validator from the last successful fetch (may be
// empty); notModified=true means the remote confirmed the cached copy is
// current and data is nil. It returns ErrChanged when the registration is no
// longer the one it was given by the time it has read the secret for it.
type Fetcher interface {
	Fetch(db store.KeepassDatabase, etagIn string) (data []byte, etagOut string, notModified bool, err error)
}

// SecretReader returns a vault secret by account, and whether the vault is
// currently unlocked. Injected so this package doesn't import creds.
type SecretReader interface {
	Get(account string) (string, bool, error)
	Unlocked() bool
}

// Freshness describes where the secret behind a resolve came from, for the UI.
type Freshness string

const (
	FreshLocal   Freshness = "local"   // local file, always current
	FreshFetched Freshness = "fetched" // just pulled from remote
	FreshCached  Freshness = "cached"  // cache within staleAfter, no re-check
	FreshStale   Freshness = "stale"   // cache used because remote was unreachable
)

// openState is one decrypted database plus when it was opened and the freshness
// of the underlying file.
type openState struct {
	db       *DB
	openedAt time.Time
	fresh    Freshness
	file     os.FileInfo // a local database's file, as it was when read
	// failed is that file, later, in the last state that did not open, and
	// failingSince when the first such one was seen; a good open starts anew.
	// saving: failed was caught while it was being saved.
	failed       os.FileInfo
	failingSince time.Time
	saving       bool
}

// savingStill reports that the open copy may stand in for a file caught while it
// is saved. Once per failure, however often the file changes: an entry deleted
// there must not go on signing in.
func (st *openState) savingStill() bool {
	return st.saving && time.Since(st.failingSince) < saveTime
}

// isFile reports that the file at path is still the one looked at as fi.
func isFile(path string, fi os.FileInfo) bool {
	now, err := os.Stat(path)
	return err == nil && sameState(now, fi)
}

func sameState(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

// Manager is concurrency-safe. resolve/open take the lock only around map
// access and the (serialized) open of a given database.
type Manager struct {
	store    *store.DB
	secrets  SecretReader
	fetcher  Fetcher
	cacheDir string

	mu   sync.Mutex
	open map[string]*openState // dbID -> decrypted state
	// opening serialises the open of one database (fetch, KDF) without
	// m.mu, so other databases and Forget never wait on a WebDAV / SFTP
	// fetch or a host-key prompt. gen counts Forgets: an open that started
	// before one is not stored.
	opening map[string]*sync.Mutex
	gen     uint64
	// dbGen counts DeleteCache per database, so dropping one database's
	// cache does not cancel another's open.
	dbGen map[string]uint64
}

// current is nil when neither a Forget nor this database's DeleteCache ran
// since gen / dgen were read, and otherwise says which. Caller holds m.mu.
func (m *Manager) current(id string, gen, dgen uint64) error {
	switch {
	case m.gen != gen:
		return ErrVaultLocked
	case m.dbGen[id] != dgen:
		return ErrChanged
	}
	return nil
}

// relabel replaces an open database's state by one with another freshness: the
// one before may still be read by who got it. Caller holds m.mu.
func (m *Manager) relabel(id string, st *openState, fresh Freshness) *openState {
	cp := *st
	cp.fresh = fresh
	m.open[id] = &cp
	return &cp
}

// dbLock is the open lock of one database.
func (m *Manager) dbLock(id string) *sync.Mutex {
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

// NewManager wires the manager. cacheDir is where remote .kdbx bytes are cached
// (created on demand, 0700).
func NewManager(db *store.DB, secrets SecretReader, fetcher Fetcher, cacheDir string) *Manager {
	return &Manager{
		store:    db,
		secrets:  secrets,
		fetcher:  fetcher,
		cacheDir: cacheDir,
		open:     make(map[string]*openState),
	}
}

// Forget drops every decrypted database. Called when the vault locks so KeePass
// secrets never outlive the vault - same lifecycle guarantee.
func (m *Manager) Forget() {
	m.mu.Lock()
	m.open = make(map[string]*openState)
	m.gen++
	m.mu.Unlock()
}

// Resolve returns the secret for a credential reference, opening/refreshing the
// database as needed. The returned Freshness lets the caller surface where the
// secret came from (and warn when it's stale-because-offline).
func (m *Manager) Resolve(ref store.KeepassRef) (secret string, fresh Freshness, err error) {
	return m.resolve(ref, (*DB).Resolve)
}

// ResolveText is Resolve for a field of the entry alone: an attachment of
// that name is not one.
func (m *Manager) ResolveText(ref store.KeepassRef) (secret string, fresh Freshness, err error) {
	return m.resolve(ref, (*DB).ResolveText)
}

func (m *Manager) resolve(ref store.KeepassRef, field func(*DB, string, string) (string, error)) (secret string, fresh Freshness, err error) {
	if !m.secrets.Unlocked() {
		return "", "", ErrVaultLocked
	}
	var st *openState
	kdb, err := m.store.GetKeepassDatabase(ref.DBID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", fmt.Errorf("keepass: database %s: %w", ref.DBID, err)
	}
	if err != nil {
		// Database registrations are per machine and do not travel with
		// profile sync, but credentials do: a credential made on another
		// machine names that machine's database id. Use the registered
		// database here that holds the entry (entry UUIDs survive copies
		// of the .kdbx); the credential is not rewritten.
		if st, err = m.databaseHolding(ref.EntryUUID); err != nil {
			return "", "", err
		}
	} else if st, err = m.ensureOpen(*kdb, false); err != nil {
		return "", "", err
	}
	sec, err := field(st.db, ref.EntryUUID, ref.Field)
	if err != nil {
		return "", st.fresh, err
	}
	return sec, st.fresh, nil
}

// databaseHolding opens the registered databases in list order and
// returns the first that holds an entry, for a reference whose database id
// is not registered on this machine.
func (m *Manager) databaseHolding(entryUUID string) (*openState, error) {
	dbs, err := m.store.ListKeepassDatabases()
	if err != nil {
		return nil, err
	}
	if len(dbs) == 0 {
		return nil, errors.New("keepass: no KeePass database is registered on this machine (Settings - External secrets)")
	}
	var lastErr error
	for i := range dbs {
		st, err := m.ensureOpen(dbs[i], false)
		if err != nil {
			// ErrVaultLocked also means "this one's unlock secret is not
			// stored": only a vault that really locked stops the search.
			if errors.Is(err, ErrVaultLocked) && !m.secrets.Unlocked() {
				return nil, err // locked meanwhile: not a reason to open the next one
			}
			lastErr = err
			continue
		}
		if st.db.Has(entryUUID) {
			return st, nil
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("keepass: the entry's database is not registered on this machine and a registered one could not be opened: %w", lastErr)
	}
	return nil, fmt.Errorf("keepass: the entry's database is not registered on this machine, and no registered database holds it: %w", ErrEntryNotFound)
}

// Refresh forces a re-fetch + re-open of one database, ignoring staleness.
// Returns the resulting freshness (FreshFetched on success).
func (m *Manager) Refresh(dbID string) (Freshness, error) {
	if !m.secrets.Unlocked() {
		return "", ErrVaultLocked
	}
	kdb, err := m.store.GetKeepassDatabase(dbID)
	if err != nil {
		return "", err
	}
	st, err := m.ensureOpen(*kdb, true)
	if err != nil {
		return "", err
	}
	return st.fresh, nil
}

// Browse opens (if needed) and returns the entry tree for the picker.
func (m *Manager) Browse(dbID string) ([]GroupInfo, error) {
	if !m.secrets.Unlocked() {
		return nil, ErrVaultLocked
	}
	kdb, err := m.store.GetKeepassDatabase(dbID)
	if err != nil {
		return nil, err
	}
	st, err := m.ensureOpen(*kdb, false)
	if err != nil {
		return nil, err
	}
	return st.db.Browse(), nil
}

// ErrVaultLocked signals the caller to run the unlock gate before retrying,
// mirroring the SSH layer's ErrVaultLockedT.
var ErrVaultLocked = errors.New("keepass: vault is locked")

// ErrChanged: the registration was edited while the database was being opened.
var ErrChanged = errors.New("keepass: the database's registration was changed meanwhile, try again")

// ensureOpen returns a decrypted database, fetching/re-opening per the
// freshness policy. force=true always re-fetches (manual refresh).
func (m *Manager) ensureOpen(kdb store.KeepassDatabase, force bool) (*openState, error) {
	// The fetch and the KDF run under this database's lock only; m.mu is
	// taken for the map.
	lk := m.dbLock(kdb.ID)
	lk.Lock()
	defer lk.Unlock()
	for try := 0; ; try++ {
		// As it is now: it may have been edited while this one waited.
		now, err := m.store.GetKeepassDatabase(kdb.ID)
		if err != nil {
			return nil, fmt.Errorf("keepass: database %s: %w", kdb.ID, err)
		}
		st, err := m.openNow(*now, force)
		if try < 3 && errors.Is(err, ErrChanged) {
			continue
		}
		return st, err
	}
}

// openNow is ensureOpen for the registration as just read, under its lock.
func (m *Manager) openNow(kdb store.KeepassDatabase, force bool) (*openState, error) {
	m.mu.Lock()
	cur, have := m.open[kdb.ID]
	gen, dgen := m.gen, m.dbGen[kdb.ID]
	m.mu.Unlock()
	reuse := func(fresh Freshness) (*openState, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.current(kdb.ID, gen, dgen); err != nil {
			return nil, err
		}
		if fresh == FreshCached && cur.fresh == FreshStale {
			fresh = FreshStale // still that copy, until the server answers
		} else if fresh == FreshStale {
			// The next look waits as after any open, or every login would
			// wait for a server that is out of reach.
			cur.openedAt = time.Now()
		}
		return m.relabel(kdb.ID, cur, fresh), nil
	}
	if have && !force {
		// A local file saved since is read again: an entry deleted there must
		// not go on signing in. Out of reach (a stick pulled out), the open
		// copy serves on, marked stale. Looked at without m.mu: a network
		// drive can take its time.
		if kdb.Source == store.KeepassLocal {
			if isFile(kdb.Path, cur.file) {
				m.mu.Lock()
				cur.failed, cur.failingSince, cur.saving = nil, time.Time{}, false
				m.mu.Unlock()
				return reuse(FreshLocal)
			}
			// Tried a moment ago: every one of many logins would wait again.
			if cur.savingStill() && isFile(kdb.Path, cur.failed) {
				return reuse(FreshStale)
			}
		} else if time.Since(cur.openedAt) < staleAfter {
			return reuse(FreshCached)
		}
	}

	still := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.current(kdb.ID, gen, dgen)
	}
	got, err := m.loadBytes(kdb, force || have, still)
	if errors.Is(err, ErrChanged) {
		return nil, err
	}
	if err != nil {
		// If a re-check failed but we still hold a decrypted copy, keep serving
		// it and mark it stale rather than breaking an in-flight connect.
		if have {
			return reuse(FreshStale)
		}
		return nil, err
	}

	if have && got.fresh == FreshStale {
		// The open one is never older than the copy on disk, and newer when
		// that could not be stored.
		return reuse(FreshStale)
	}

	master, keyFile, err := m.unlockMaterial(kdb)
	if err != nil {
		return nil, err
	}
	db, err := Open(got.raw, keyFile, master)
	if kdb.Source == store.KeepassLocal && have && !force && err != nil {
		// Perhaps caught while it is being saved: then it changes as we look,
		// or its time is recent (by the clock of its drive, which may be off).
		// One that stays unreadable, or has another password now, is reported.
		first := got.file
		for try := 0; try < 3 && err != nil && !sameState(first, cur.failed); try++ {
			time.Sleep(savePause)
			if serr := still(); serr != nil {
				return nil, serr
			}
			if again, lerr := m.loadBytes(kdb, false, still); lerr == nil {
				got = again
				db, err = Open(got.raw, keyFile, master)
			}
		}
		if err != nil {
			m.mu.Lock()
			cur.saving = !sameState(first, got.file) || time.Since(got.file.ModTime()).Abs() < saveTime
			cur.failed = got.file
			if cur.failingSince.IsZero() {
				cur.failingSince = time.Now()
			}
			m.mu.Unlock()
			if cur.savingStill() {
				log.Printf("keepass: %s does not open, perhaps it is being saved; the open copy is used: %v", kdb.Name, err)
				return reuse(FreshStale)
			}
		}
	}
	if err != nil {
		// With a password that was changed meanwhile it is no error of the file.
		if serr := still(); serr != nil {
			return nil, serr
		}
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.current(kdb.ID, gen, dgen); err != nil {
		return nil, err // do not store it
	}
	// Only now does the answer replace the copy on disk: a sign-in page is an
	// answer too, and the copy is all there is when the server is out of
	// reach. One that could not be stored is no reason to refuse the login it
	// was fetched for; the etag stays too, so the next fetch brings it again.
	if got.fresh == FreshFetched {
		if err := m.writeCache(kdb.ID, got.raw); err != nil {
			log.Printf("keepass: the offline copy of %s was not updated: %v", kdb.ID, err)
		} else {
			_ = m.store.TouchKeepassFetch(kdb.ID, time.Now().Unix(), got.etag)
		}
	}
	st := &openState{db: db, openedAt: time.Now(), fresh: got.fresh, file: got.file}
	m.open[kdb.ID] = st
	return st, nil
}

// A local file that does not open is looked at again after savePause, and the
// open copy used in its place for saveTime.
var savePause = 300 * time.Millisecond // a test makes it longer

const saveTime = 30 * time.Second

// loaded is what loadBytes found.
type loaded struct {
	raw   []byte
	fresh Freshness
	etag  string      // of fetched bytes
	file  os.FileInfo // of a local file
}

// loadBytes returns the encrypted .kdbx bytes and their freshness. For local
// sources it reads the file. For remote sources it fetches (conditional GET
// when recheck is set and an ETag exists), falling back to the on-disk cache.
// still refuses an answer that came too late: the database was edited or the
// vault locked meanwhile. Fetched bytes are the caller's to store.
func (m *Manager) loadBytes(kdb store.KeepassDatabase, recheck bool, still func() error) (loaded, error) {
	if kdb.Source == store.KeepassLocal {
		// Looked at before the read: saved in between, it is read once more.
		fi, err := os.Stat(kdb.Path)
		if err == nil {
			var b []byte
			if b, err = os.ReadFile(kdb.Path); err == nil {
				return loaded{raw: b, fresh: FreshLocal, file: fi}, nil
			}
		}
		return loaded{}, fmt.Errorf("keepass: read %s: %w", kdb.Path, err)
	}

	etagIn := ""
	if recheck {
		etagIn = kdb.LastETag
	}
	data, etagOut, notModified, err := m.fetcher.Fetch(kdb, etagIn)
	if errors.Is(err, ErrChanged) {
		return loaded{}, err
	}
	if err := still(); err != nil {
		return loaded{}, err
	}
	if err != nil {
		// Remote unreachable: use the cache if we have one.
		if cached, cerr := m.readCache(kdb.ID); cerr == nil {
			return loaded{raw: cached, fresh: FreshStale}, nil
		}
		return loaded{}, fmt.Errorf("keepass: fetch %s and no cache: %w", kdb.Name, err)
	}
	if notModified {
		cached, cerr := m.readCache(kdb.ID)
		if cerr != nil {
			return loaded{}, fmt.Errorf("keepass: remote unchanged but cache missing: %w", cerr)
		}
		_ = m.store.TouchKeepassFetch(kdb.ID, time.Now().Unix(), etagOut)
		return loaded{raw: cached, fresh: FreshCached}, nil
	}
	return loaded{raw: data, fresh: FreshFetched, etag: etagOut}, nil
}

func (m *Manager) unlockMaterial(kdb store.KeepassDatabase) (master string, keyFile []byte, err error) {
	if kdb.MasterRef != "" {
		pw, ok, gerr := m.secrets.Get(kdb.MasterRef)
		if gerr != nil {
			return "", nil, fmt.Errorf("keepass: read master from vault: %w", gerr)
		}
		if !ok {
			if m.secrets.Unlocked() {
				return "", nil, fmt.Errorf("keepass: the master password of %s is not stored on this machine; set it under Settings - External secrets", kdb.Name)
			}
			return "", nil, ErrVaultLocked
		}
		master = pw
	}
	if kdb.KeyfileRef != "" {
		kf, ok, gerr := m.secrets.Get(kdb.KeyfileRef)
		if gerr != nil {
			return "", nil, fmt.Errorf("keepass: read key file from vault: %w", gerr)
		}
		if !ok {
			if m.secrets.Unlocked() {
				return "", nil, fmt.Errorf("keepass: the key file of %s is not stored on this machine; set it under Settings - External secrets", kdb.Name)
			}
			return "", nil, ErrVaultLocked
		}
		keyFile = []byte(kf)
	}
	if master == "" && len(keyFile) == 0 {
		return "", nil, errors.New("keepass: no master password or key file configured")
	}
	return master, keyFile, nil
}

func (m *Manager) cachePath(dbID string) string {
	return filepath.Join(m.cacheDir, dbID+".kdbx")
}

func (m *Manager) readCache(dbID string) ([]byte, error) {
	return os.ReadFile(m.cachePath(dbID))
}

func (m *Manager) writeCache(dbID string, data []byte) error {
	if err := os.MkdirAll(m.cacheDir, 0o700); err != nil {
		return fmt.Errorf("keepass: cache dir: %w", err)
	}
	// The cached blob is the encrypted .kdbx; 0600 anyway (defence in depth -
	// it is worthless without the vault-held master).
	// Next to it first: a write cut short must not cost the copy there is.
	tmp := m.cachePath(dbID) + ".tmp"
	err := os.WriteFile(tmp, data, 0o600)
	if err == nil {
		err = os.Rename(tmp, m.cachePath(dbID))
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// DeleteCache removes a database's cached bytes (called when the database is
// deregistered).
func (m *Manager) DeleteCache(dbID string) {
	m.mu.Lock()
	_ = os.Remove(m.cachePath(dbID)) // under the lock that writes it (loadBytes)
	delete(m.open, dbID)
	if m.dbGen == nil {
		m.dbGen = map[string]uint64{}
	}
	m.dbGen[dbID]++
	m.mu.Unlock()
}
