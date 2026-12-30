package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ssh-tool/internal/backup"
	"ssh-tool/internal/store"
)

const (
	metaName     = "meta.json"
	snapshotName = "snapshot.stb"
	// Each device uploads under a name of its own: with one name for all, two
	// machines pushing at once would move each other's upload into place.
	snapshotTmp = "snapshot.stb.uploading"
)

// Waits between the tries of a step that another machine's push, or a short
// network failure, can disturb. Tests shorten them.
var (
	commitRetryWait   = 2 * time.Second
	snapshotRetryWait = 2 * time.Second
)

const (
	commitTries   = 3
	snapshotTries = 4
)

// Transport is the small storage surface sync needs from a backend. The
// server only ever sees ciphertext (the sealed snapshot) plus the tiny
// plaintext meta.json, so a transport is just a named blob store. WebDAV
// and SFTP both implement it. Get returns ErrNotFound for a missing name;
// Move overwrites the destination (atomic snapshot replacement); EnsureDir
// creates the sync directory if missing.
type Transport interface {
	EnsureDir() error
	Get(name string) ([]byte, error)
	Put(name string, data []byte) error
	Move(from, to string) error
	// Close releases any held connection. No-op for the stateless WebDAV
	// transport; SFTP closes its SSH session. Callers defer it after
	// building a transport so the SFTP connection doesn't leak.
	Close()
}

// Meta is the small plaintext commit record next to the snapshot.
// Generation is the optimistic-concurrency token: push requires the
// remote generation to equal the one this machine last saw. Carries
// no sensitive data - device is a user-chosen label / hostname.
type Meta struct {
	Format       int    `json:"format"`
	Generation   int64  `json:"generation"`
	UpdatedAt    string `json:"updated_at"`
	Device       string `json:"device"`
	AppVersion   string `json:"app_version"`
	SnapshotSize int64  `json:"snapshot_size"`
	// CatalogShadow is the nonce of the snapshot's catalog shadow tables
	// (store.ShadowSnapshot). Apps without catalog support rewrite
	// meta.json without it, which is how a pull tells a current shadow
	// from a stale one an older app carried along.
	CatalogShadow string `json:"catalog_shadow,omitempty"`
	// SnapshotSHA256 names the snapshot this record belongs to. The two are
	// separate files: a push that stops between them, or two at once, leaves
	// a snapshot under another push's record. Empty from an older app.
	SnapshotSHA256 string `json:"snapshot_sha256,omitempty"`
}

// Commit identifies one push. The generation alone does not: two machines that
// push at the same moment both make the same next number.
func (m *Meta) Commit() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%d\x00%s\x00%s",
		m.Generation, m.UpdatedAt, m.Device, m.SnapshotSize, m.CatalogShadow, m.SnapshotSHA256)))
	return hex.EncodeToString(sum[:8])
}

// Known is the push this machine last saw on the remote: its own, or the one
// it pulled.
type Known struct {
	Generation int64  // 0: never synced
	Commit     string // Meta.Commit; "" when only the number is known
}

func (k Known) is(m *Meta) bool {
	return m.Generation == k.Generation && (k.Commit == "" || m.Commit() == k.Commit)
}

// FetchMeta reads the remote commit record. ErrNotFound when the
// directory has never been pushed to.
func FetchMeta(dav Transport) (*Meta, error) {
	raw, err := dav.Get(metaName)
	if err != nil {
		return nil, err
	}
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("remote meta.json is corrupt: %w", err)
	}
	return &m, nil
}

// PushResult reports what landed.
type PushResult struct {
	Generation   int64  `json:"generation"`
	SnapshotSize int64  `json:"snapshot_size"`
	Commit       string `json:"-"`
}

// PushOptions is one push.
type PushOptions struct {
	StoreDBPath, VaultEncPath string
	Passphrase                string
	AppVersion, Device        string
	// Known: unless Force is set, any other push on the remote aborts this one
	// with a pull-first error, so a second machine's changes can't be silently
	// overwritten.
	Known Known
	Force bool
	// BeforeSeal (optional) runs with the NEW generation after the guard passes
	// but before the snapshot is sealed. The caller persists the generation
	// into the store there, so the uploaded snapshot already carries it - a
	// machine that later pulls this snapshot comes up in-sync instead of
	// perpetually one generation behind its own data. On any later push error
	// the caller must roll the value back.
	BeforeSeal func(gen int64) error
	// BeforeCommit (optional) runs right before the record that makes the push
	// count is written. From here on the push can have landed although it
	// reports an error (the answer got lost, the app was closed): what is noted
	// here lets the caller know its own push when it meets it again.
	BeforeCommit func(commit string) error
}

// Push seals the live profile into a backup envelope and uploads it.
func Push(dav Transport, o PushOptions) (*PushResult, error) {
	if o.Passphrase == "" {
		return nil, fmt.Errorf("sync passphrase is not set")
	}
	if err := dav.EnsureDir(); err != nil {
		return nil, fmt.Errorf("sync dir: %w", err)
	}

	remote, err := fetchMetaOrNil(dav)
	if err != nil {
		return nil, err
	}
	if remote != nil && !o.Known.is(remote) && !o.Force {
		if remote.Generation == o.Known.Generation {
			return nil, fmt.Errorf(
				"another machine (%s) pushed generation %d at the same time as this one - pull first, or force-push to overwrite: %w",
				remote.Device, remote.Generation, ErrGenerationConflict)
		}
		return nil, fmt.Errorf(
			"remote has generation %d (last seen here: %d) - pull first, or force-push to overwrite: %w",
			remote.Generation, o.Known.Generation, ErrGenerationConflict)
	}

	gen := o.Known.Generation + 1
	if remote != nil && remote.Generation >= gen {
		gen = remote.Generation + 1 // force-push over a diverged remote
	}
	if o.BeforeSeal != nil {
		if err := o.BeforeSeal(gen); err != nil {
			return nil, fmt.Errorf("persist generation: %w", err)
		}
	}

	// Seal locally: same envelope as Backup (store.db via VACUUM INTO
	// + vault.enc, argon2id + XChaCha20-Poly1305). The server only
	// ever receives this ciphertext.
	tmp, err := os.CreateTemp("", "ssh-tool-sync-*.stb")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	nonce := store.NewShadowNonce()
	if err := backup.CreateWithNonce(tmpPath, o.StoreDBPath, o.VaultEncPath, o.Passphrase, o.AppVersion, nonce); err != nil {
		return nil, fmt.Errorf("seal snapshot: %w", err)
	}
	blob, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}

	// Upload snapshot under a temp name, MOVE over the live one
	// (atomic on real WebDAV servers), then commit by writing meta
	// LAST - a reader that sees the new meta is guaranteed the new
	// snapshot is fully in place.
	upload := uploadName(o.Device)
	if err := dav.Put(upload, blob); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(blob)
	meta := &Meta{
		Format:         1,
		Generation:     gen,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
		Device:         o.Device,
		AppVersion:     o.AppVersion,
		SnapshotSize:   int64(len(blob)),
		CatalogShadow:  nonce,
		SnapshotSHA256: hex.EncodeToString(sum[:]),
	}
	// Noted while the remote is still untouched: failing here costs nothing.
	if o.BeforeCommit != nil {
		if err := o.BeforeCommit(meta.Commit()); err != nil {
			return nil, fmt.Errorf("note the push: %w", err)
		}
	}
	// The upload is what takes long: another machine may have pushed
	// meanwhile. The storage offers no lock all backends share, so two pushes
	// can still cross within the few requests below; commit sorts that out.
	now, err := fetchMetaOrNil(dav)
	if err != nil {
		return nil, err
	}
	if !sameCommit(remote, now) {
		return nil, fmt.Errorf("another machine pushed while this push was uploading - pull first, or push again: %w", ErrGenerationConflict)
	}
	if err := putInPlace(dav, upload, blob); err != nil {
		return nil, err
	}
	if err := commit(dav, remote, meta, func() error {
		if err := dav.Put(upload, blob); err != nil {
			return err
		}
		return putInPlace(dav, upload, blob)
	}); err != nil {
		return nil, err
	}
	return &PushResult{Generation: gen, SnapshotSize: int64(len(blob)), Commit: meta.Commit()}, nil
}

// putInPlace makes the uploaded snapshot the live one.
func putInPlace(dav Transport, upload string, blob []byte) error {
	if err := dav.Move(upload, snapshotName); err != nil {
		// Some minimal servers lack MOVE - fall back to a direct PUT.
		if err2 := dav.Put(snapshotName, blob); err2 != nil {
			return fmt.Errorf("snapshot upload: %v (MOVE: %v)", err2, err)
		}
	}
	return nil
}

// commit writes the record that makes a push count, and makes sure that record
// and snapshot are of one push when it ends. base is the record the push started
// from, again brings this push's snapshot into place once more.
//
// The snapshot of this push is in place already. When another push crosses it,
// whoever holds the record puts its own snapshot back, and whoever holds the
// snapshot under another's record writes its own: both roads end in one whole
// push, and the other machine sees that it is not its own.
func commit(dav Transport, base, meta *Meta, again func() error) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	inPlace := true // the snapshot, as far as this push knows
	for try := 1; ; try++ {
		perr := dav.Put(metaName, raw)
		state := lookAt(dav, base, meta)
		repaired := state == pushNoSnapshot
		if repaired {
			aerr := again()
			inPlace = aerr == nil
			perr = errors.Join(perr, aerr)
			state = lookAt(dav, base, meta)
		}
		switch {
		case state == pushDone:
			return nil // also when the answer to the PUT got lost
		case state == pushGone:
			return errPushGone
		case state == pushUnknown && perr == nil && inPlace && !repaired:
			return nil // written, and nothing says otherwise
		case state == pushNoSnapshot && inPlace && try == commitTries:
			return nil // put back each time; the storage still shows the one before
		case state == pushNoRecord && try == commitTries:
			// Whoever wrote that record a moment ago brings its snapshot back.
			return errPushGone
		case try == commitTries:
			if perr == nil {
				perr = errors.New("the snapshot could not be put in place")
			}
			return fmt.Errorf("commit meta: %w", perr)
		}
		time.Sleep(commitRetryWait)
		// Not over a push that another machine finished during the wait.
		switch lookAt(dav, base, meta) {
		case pushDone:
			return nil
		case pushGone:
			return errPushGone
		}
	}
}

type pushState int

const (
	pushUnknown    pushState = iota // the remote did not answer, or shows what was there before
	pushDone                        // record and snapshot are this push's
	pushGone                        // both are another push's
	pushNoSnapshot                  // the record is this push's, the snapshot is not
	pushNoRecord                    // the snapshot is this push's, the record is another's
)

func lookAt(dav Transport, base, meta *Meta) pushState {
	now, err := fetchMetaOrNil(dav)
	if err != nil || now == nil {
		return pushUnknown
	}
	own := sameCommit(now, meta)
	if !own && sameCommit(now, base) {
		return pushUnknown
	}
	blob, err := dav.Get(snapshotName)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return pushUnknown
	}
	sum := sha256.Sum256(blob)
	in := err == nil && hex.EncodeToString(sum[:]) == meta.SnapshotSHA256
	switch {
	case own && in:
		return pushDone
	case own:
		return pushNoSnapshot
	case in:
		return pushNoRecord
	}
	return pushGone
}

func fetchMetaOrNil(dav Transport) (*Meta, error) {
	m, err := FetchMeta(dav)
	if errors.Is(err, ErrNotFound) {
		return nil, nil // nothing pushed yet
	}
	return m, err
}

func sameCommit(a, b *Meta) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Commit() == b.Commit()
}

// uploadName is the device's own temporary name: always the same, so an upload
// that was cut short is overwritten by the next one.
func uploadName(device string) string {
	sum := sha256.Sum256([]byte(device))
	return snapshotTmp + "-" + hex.EncodeToString(sum[:4])
}

// ErrSnapshotMoving: the snapshot on the remote is not the one its record
// names, so it is not taken: another machine is pushing, or its push was cut
// short.
var ErrSnapshotMoving = errors.New("the synced snapshot does not match its record")

// FetchSnapshot downloads the remote's record and the snapshot it belongs to.
func FetchSnapshot(dav Transport) (*Meta, []byte, error) {
	for try := 1; ; try++ {
		meta, err := FetchMeta(dav)
		if errors.Is(err, ErrNotFound) {
			return nil, nil, fmt.Errorf("nothing to pull - the sync folder is empty")
		}
		if err != nil {
			return nil, nil, err
		}
		blob, err := dav.Get(snapshotName)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, nil, err
		}
		if err == nil {
			sum := sha256.Sum256(blob)
			if meta.SnapshotSHA256 == "" || meta.SnapshotSHA256 == hex.EncodeToString(sum[:]) {
				return meta, blob, nil
			}
		}
		if try < snapshotTries {
			time.Sleep(snapshotRetryWait)
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("remote meta exists but the snapshot is missing - re-push from the other machine")
		}
		return nil, nil, fmt.Errorf("%w: another machine is pushing right now, or its push was cut short. Try again in a moment; if it stays, push again from %s", ErrSnapshotMoving, meta.Device)
	}
}

// ErrGenerationConflict: the remote moved on since this machine last saw
// it; a plain push is refused.
var ErrGenerationConflict = errors.New("generation conflict")

var errPushGone = fmt.Errorf("another machine pushed at the same time - pull first, or force-push to overwrite: %w", ErrGenerationConflict)

// IsGenerationConflict reports whether a push failed only because the
// remote moved on.
func IsGenerationConflict(err error) bool { return errors.Is(err, ErrGenerationConflict) }

// CatalogRepushAction decides what a pending catalog repush does on an
// auto-sync tick that found the profile otherwise clean (see the app's
// sync_catalog.go). remoteGen < 0 means the remote could not be read
// (offline): keep the marker and try again later. The marker never causes
// a push without catalog data here, and never survives a remote that moved
// on, so it cannot turn into a push conflict.
func CatalogRepushAction(pending, hasCatalog bool, remoteGen, localGen int64) (push, drop bool) {
	switch {
	case !pending:
		return false, false
	case !hasCatalog:
		return false, true
	case remoteGen < 0:
		return false, false
	case remoteGen == localGen:
		return true, false
	default:
		return false, true
	}
}

// PullResult reports what was staged.
type PullResult struct {
	Generation int64  `json:"generation"`
	Device     string `json:"device"`
	UpdatedAt  string `json:"updated_at"`
	Commit     string `json:"-"`
}

// Pull downloads the remote snapshot and stages it through the
// backup-restore path (pending-restore dir + READY flag, applied on
// next start - live SQLite files can't be swapped in-process on
// Windows). The caller tells the user to restart.
//
// livePassphrase seals the safety copy of what is here now (backup.RestoreWith).
//
// prepare (optional) gets the pulled meta and returns the PrepareStore step
// for the staging, so the caller can apply its catalog rules to the file.
func Pull(dav Transport, passphrase, livePassphrase, storeDBPath, vaultEncPath string, prepare func(*Meta) backup.PrepareStore) (*PullResult, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("sync passphrase is not set")
	}
	meta, blob, err := FetchSnapshot(dav)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "ssh-tool-sync-*.stb")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(blob); err != nil {
		_ = tmp.Close()
		os.Remove(tmpPath)
		return nil, err
	}
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	// First pull on a brand-new machine: the vault may never have
	// been written. Restore() seals a pre-restore safety snapshot of
	// the LIVE files and errors on a missing vault.enc - an empty
	// placeholder keeps that path working (it's immediately replaced
	// by the restored vault anyway).
	if _, err := os.Stat(vaultEncPath); os.IsNotExist(err) {
		if err := os.WriteFile(vaultEncPath, []byte{}, 0o600); err != nil {
			return nil, fmt.Errorf("placeholder vault: %w", err)
		}
	}

	var ps backup.PrepareStore
	if prepare != nil {
		ps = prepare(meta)
	}
	if err := backup.RestoreWith(tmpPath, passphrase, livePassphrase, storeDBPath, vaultEncPath, ps); err != nil {
		return nil, err
	}
	return &PullResult{Generation: meta.Generation, Device: meta.Device, UpdatedAt: meta.UpdatedAt, Commit: meta.Commit()}, nil
}

// DefaultDevice is the label written into meta.json - hostname with a
// sensible fallback.
func DefaultDevice() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return filepath.Base(os.Args[0])
}
