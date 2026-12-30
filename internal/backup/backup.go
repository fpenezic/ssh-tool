// Package backup creates and restores encrypted snapshots of the user's
// data directory. A backup bundles store.db + vault.enc + a manifest
// into a single XChaCha20-Poly1305 payload keyed by the user's vault
// master passphrase. The machine-bound sidecar is intentionally NOT
// included - restores on a different machine fall through to the
// passphrase prompt, and the sidecar regenerates after the first
// successful unlock there.
//
// Restore takes a safety snapshot of the current store.db + vault.enc
// before overwriting them, so a mistaken restore leaves an undo path
// next to the data files.
package backup

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	_ "modernc.org/sqlite"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

var base64Std = base64.StdEncoding

// File layout (little-endian where applicable):
//
//	magic           "SSHTOOL\x01"        8 bytes
//	salt_len        1 byte = 16
//	salt            16 bytes (Argon2id)
//	kdf_time        4 bytes (uint32, big-endian)
//	kdf_memory_kib  4 bytes (uint32, big-endian)
//	kdf_threads     1 byte
//	nonce_len       1 byte = 24
//	nonce           24 bytes (XChaCha20 nonce)
//	ciphertext      remainder (AEAD-sealed tar payload + auth tag)
//
// Plaintext payload is a JSON envelope:
//
//	{
//	  "version": 1,
//	  "created_at": "...",
//	  "app_version": "...",
//	  "store_db": "<base64>",
//	  "vault_enc": "<base64>",
//	  "store_sha256": "...",
//	  "vault_sha256": "..."
//	}

const (
	// magic identifies the on-disk format and version. v1 sealed
	// the JSON envelope with nil AAD - leaving the header (kdf
	// params, salt, nonce) unauthenticated. v2 keeps the same layout
	// but binds the entire header as AEAD additional data, so any
	// tamper of those bytes fails the Poly1305 tag at Open(). v1
	// files still decrypt via decodeLegacyV1 for backward compat.
	magic       = "SSHTOOL\x02"
	legacyMagic = "SSHTOOL\x01"
	currentVer  = 1
	kdfTime     = 2
	kdfMemKiB   = 64 * 1024 // 64 MiB - backups can afford it (one-shot, not interactive)
	kdfThreads  = 1
	saltLen     = 16
	nonceLen    = 24 // XChaCha20
	keyLen      = 32
	backupExt   = ".sshtool-backup"
	backupDir   = "backups"
	snapshotDir = "pre-restore"
)

var ErrWrongPassphrase = errors.New("backup: wrong passphrase or corrupted file")

// Envelope is the JSON payload sealed inside the AEAD ciphertext.
type Envelope struct {
	Version     int    `json:"version"`
	CreatedAt   string `json:"created_at"`
	AppVersion  string `json:"app_version"`
	StoreDBB64  string `json:"store_db"`
	VaultEncB64 string `json:"vault_enc"`
	StoreSHA256 string `json:"store_sha256"`
	VaultSHA256 string `json:"vault_sha256"`
}

// Info describes a backup file on disk without decrypting it.
type Info struct {
	Path      string    `json:"path"`
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// Create writes an encrypted backup of the data directory to destPath.
// `storeDBPath` and `vaultEncPath` are the live data files; storeDBPath
// is snapshotted via SQLite's VACUUM INTO to dodge the WAL.
// `passphrase` must match the live vault passphrase (caller verifies
// that separately by attempting to unlock the vault first).
func Create(destPath, storeDBPath, vaultEncPath, passphrase, appVersion string) error {
	return CreateWithNonce(destPath, storeDBPath, vaultEncPath, passphrase, appVersion, store.NewShadowNonce())
}

// CreateOwn is Create under the vault's own passphrase: refused when passphrase
// does not open the very vault that goes into the backup, whose store it would
// otherwise seal with one that no longer counts.
func CreateOwn(destPath, storeDBPath, vaultEncPath, passphrase, appVersion string) error {
	return create(destPath, storeDBPath, vaultEncPath, passphrase, appVersion, store.NewShadowNonce(), true)
}

// CreateWithNonce is Create with the catalog shadow nonce given by the
// caller: sync push writes the same nonce into its meta.json, so a later
// pull can tell this snapshot's shadow tables from stale ones
// (store.ShadowSnapshot). The snapshot copy is shadowed before sealing;
// the live store is never touched.
func CreateWithNonce(destPath, storeDBPath, vaultEncPath, passphrase, appVersion, shadowNonce string) error {
	return create(destPath, storeDBPath, vaultEncPath, passphrase, appVersion, shadowNonce, false)
}

func create(destPath, storeDBPath, vaultEncPath, passphrase, appVersion, shadowNonce string, own bool) error {
	if passphrase == "" {
		return errors.New("backup: empty passphrase")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return fmt.Errorf("backup: mkdir dest: %w", err)
	}

	// Atomic SQLite snapshot via VACUUM INTO.
	tmpDB, err := os.CreateTemp(filepath.Dir(destPath), "store-snap-*.db")
	if err != nil {
		return fmt.Errorf("backup: temp store: %w", err)
	}
	tmpDBPath := tmpDB.Name()
	_ = tmpDB.Close()
	_ = os.Remove(tmpDBPath) // VACUUM INTO refuses to overwrite
	defer os.Remove(tmpDBPath)

	// The two files as of one moment: a row without its secret (deleted in
	// between) would be restored as a credential that has none.
	release := creds.HoldPair()
	defer release()
	if err := sqliteSnapshot(storeDBPath, tmpDBPath); err != nil {
		return fmt.Errorf("backup: store snapshot: %w", err)
	}
	vaultBytes, err := os.ReadFile(vaultEncPath)
	if err != nil {
		return fmt.Errorf("backup: read vault: %w", err)
	}
	release()
	if own {
		if err := creds.PassphraseOpens(vaultBytes, passphrase); err != nil {
			return fmt.Errorf("backup: the vault: %w", err)
		}
	}
	if err := store.ShadowSnapshot(tmpDBPath, shadowNonce); err != nil {
		return fmt.Errorf("backup: shadow catalog rows: %w", err)
	}

	storeBytes, err := os.ReadFile(tmpDBPath)
	if err != nil {
		return fmt.Errorf("backup: read store snap: %w", err)
	}

	env := Envelope{
		Version:     currentVer,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		AppVersion:  appVersion,
		StoreDBB64:  b64(storeBytes),
		VaultEncB64: b64(vaultBytes),
		StoreSHA256: sha256hex(storeBytes),
		VaultSHA256: sha256hex(vaultBytes),
	}
	plaintext, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("backup: marshal: %w", err)
	}

	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	key := argon2.IDKey([]byte(passphrase), salt, kdfTime, kdfMemKiB, kdfThreads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return err
	}
	// Build the on-disk header up front and pass it as AAD to the
	// AEAD. This binds magic + KDF params + salt + nonce to the
	// ciphertext: an attacker who flips m=64MiB to m=1<<31 (DoS)
	// or downgrades the version byte will fail the Poly1305 tag at
	// Open() time instead of triggering an Argon2 OOM. See the
	// security audit H1 (vault) finding.
	header := buildHeader(salt, nonce, kdfTime, kdfMemKiB, kdfThreads)
	ct := aead.Seal(nil, nonce, plaintext, header)

	// Write to a sibling temp file then rename for atomicity.
	tmpOut, err := os.CreateTemp(filepath.Dir(destPath), "backup-*.tmp")
	if err != nil {
		return err
	}
	tmpOutPath := tmpOut.Name()
	if err := writeBackupRaw(tmpOut, header, ct); err != nil {
		_ = tmpOut.Close()
		_ = os.Remove(tmpOutPath)
		return err
	}
	if err := tmpOut.Close(); err != nil {
		_ = os.Remove(tmpOutPath)
		return err
	}
	if err := os.Rename(tmpOutPath, destPath); err != nil {
		_ = os.Remove(tmpOutPath)
		return err
	}
	_ = os.Chmod(destPath, 0o600)
	return nil
}

// PendingDir is the staging directory where a Restore parks the new
// store.db + vault.enc to be swapped in at next start. Live process
// handles on Windows hold store.db open, so in-place rename fails with
// "access is denied"; we defer the swap to ApplyPending before the
// next sql.Open.
const PendingDir = "pending-restore"

// PrepareStore lets the caller of RestoreWith replace the snapshot's store
// before it is staged: it gets a temporary copy of that store and returns
// the file to stage instead (the same path when nothing changes) and a
// cleanup for anything it created. An error refuses the restore and
// nothing is staged. The app uses it so that a restart-time restore never
// loses this machine's catalog data to a snapshot that cannot carry it
// (store.PrepareStagedStore).
type PrepareStore func(storeSnapshotPath string) (stagePath string, cleanup func(), err error)

func prepareStage(storeBytes []byte, prepare PrepareStore) ([]byte, error) {
	if prepare == nil {
		return storeBytes, nil
	}
	f, err := os.CreateTemp("", "ssh-tool-stage-*.db")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer os.Remove(path)
	_, werr := f.Write(storeBytes)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, werr
	}
	stage, cleanup, err := prepare(path)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return nil, err
	}
	return os.ReadFile(stage)
}

// Opens is nil when passphrase opens the backup at srcPath.
func Opens(srcPath, passphrase string) error {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	_, err = decodeAndDecrypt(raw, passphrase)
	return err
}

// Restore decrypts srcPath with passphrase, verifies checksums, snapshots
// the current live store.db + vault.enc into <dataDir>/backups/pre-restore-
// <timestamp>/, and stages the new files in <dataDir>/pending-restore/.
// The actual swap happens in ApplyPending at the next app start.
func Restore(srcPath, passphrase, storeDBPath, vaultEncPath string) error {
	return RestoreWith(srcPath, passphrase, passphrase, storeDBPath, vaultEncPath, nil)
}

// RestoreWith is Restore with a PrepareStore step before staging. passphrase
// opens srcPath; livePassphrase, the one of the vault in use, seals the safety
// copy of what is here now.
func RestoreWith(srcPath, passphrase, livePassphrase, storeDBPath, vaultEncPath string, prepare PrepareStore) error {
	return restore(srcPath, passphrase, livePassphrase, storeDBPath, vaultEncPath, prepare, false, nil)
}

// StageVaultOnly stages only the vault of srcPath for the next start: the
// caller has already applied the store live (a sync pull whose secrets are
// under another passphrase). The restart then swaps the vault alone, so
// what changed in the live store after this call (an edit, a link) is
// kept rather than replaced by the snapshot's store.
// own (may be nil) are the accounts that belong to this machine, sealed
// (creds.SealOwnAccounts): the swap puts them next to the new vault, whose
// first unlock takes them in.
func StageVaultOnly(srcPath, passphrase, livePassphrase, storeDBPath, vaultEncPath string, own []byte) error {
	return restore(srcPath, passphrase, livePassphrase, storeDBPath, vaultEncPath, nil, true, own)
}

// stageMu keeps a stage in progress and ClearStaleStaging apart: the
// STAGING flag of a running stage is not stale.
var stageMu sync.Mutex

func restore(srcPath, passphrase, livePassphrase, storeDBPath, vaultEncPath string, prepare PrepareStore, vaultOnly bool, own []byte) error {
	stageMu.Lock()
	defer stageMu.Unlock()
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	env, err := decodeAndDecrypt(raw, passphrase)
	if err != nil {
		return err
	}

	storeBytes, err := unb64(env.StoreDBB64)
	if err != nil {
		return fmt.Errorf("backup: store b64: %w", err)
	}
	vaultBytes, err := unb64(env.VaultEncB64)
	if err != nil {
		return fmt.Errorf("backup: vault b64: %w", err)
	}
	if sha256hex(storeBytes) != env.StoreSHA256 {
		return errors.New("backup: store checksum mismatch")
	}
	if sha256hex(vaultBytes) != env.VaultSHA256 {
		return errors.New("backup: vault checksum mismatch")
	}
	if vaultOnly {
		// The store staged next to the vault is this machine's live one, as
		// it is now: this binary ignores it (READY vault_only), an older one
		// that does not know vault_only swaps it in instead of failing to
		// start for want of a staged store.
		if storeBytes, err = liveStoreBytes(storeDBPath); err != nil {
			return err
		}
	} else if storeBytes, err = prepareStage(storeBytes, prepare); err != nil {
		return err
	}

	dataDir := filepath.Dir(storeDBPath)

	// Safety snapshot of current live files before we even stage.
	// We bundle them into the SAME encrypted-backup envelope as a
	// regular Create() snapshot, sealed with the live vault
	// passphrase and not the source's: it holds what is here now. Earlier
	// versions wrote raw store.db + vault.enc into a pre-restore
	// directory - that worked but left a plaintext copy of every
	// stored connection / secret on disk under 0700 dir perms only.
	// Encrypting closes that gap (audit M-finding "pre-restore
	// plaintext"); recovery is now identical to restoring any
	// other backup file.
	snapFilename := fmt.Sprintf("%s-%s%s", snapshotDir, time.Now().UTC().Format("20060102-150405"), backupExt)
	snapPath := filepath.Join(dataDir, backupDir, snapFilename)
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o700); err != nil {
		return fmt.Errorf("backup: snap dir: %w", err)
	}
	if err := Create(snapPath, storeDBPath, vaultEncPath, livePassphrase, "pre-restore"); err != nil {
		return fmt.Errorf("backup: pre-restore snapshot: %w", err)
	}

	pending := filepath.Join(dataDir, PendingDir)
	if err := os.MkdirAll(pending, 0o700); err != nil {
		return fmt.Errorf("backup: pending dir: %w", err)
	}

	// Stage encrypted copies of the new files. The passphrase the
	// caller provided is verified against the source backup, so we
	// can safely turn it into a fresh AEAD key for the per-stage
	// blobs. This closes the v0.16 audit M-finding "pending-restore
	// staging is plaintext until next start".
	// STAGING marks a stage in progress (sync stays paused, see
	// StagePending) and outlives a failed one; READY goes next, so a
	// half-replaced pair (an old store with the new vault) is never
	// applied. A successful stage removes STAGING after writing READY.
	if err := os.WriteFile(filepath.Join(pending, stagingFlag), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600); err != nil {
		return fmt.Errorf("backup: staging flag: %w", err)
	}
	if err := os.Remove(filepath.Join(pending, "READY")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backup: drop earlier ready flag: %w", err)
	}
	stagedVaultBlob, err := sealStaged(vaultBytes, passphrase)
	if err != nil {
		return fmt.Errorf("backup: seal staged vault: %w", err)
	}
	stagedStoreBlob, err := sealStaged(storeBytes, passphrase)
	if err != nil {
		return fmt.Errorf("backup: seal staged store: %w", err)
	}
	if err := atomicWrite(filepath.Join(pending, "store.db.enc"), stagedStoreBlob); err != nil {
		return fmt.Errorf("backup: stage store: %w", err)
	}
	if err := atomicWrite(filepath.Join(pending, "vault.enc.enc"), stagedVaultBlob); err != nil {
		return fmt.Errorf("backup: stage vault: %w", err)
	}
	if err := os.Remove(filepath.Join(pending, ownFile)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backup: drop an earlier stage's own secrets: %w", err)
	}
	if len(own) > 0 {
		if err := atomicWrite(filepath.Join(pending, ownFile), own); err != nil {
			return fmt.Errorf("backup: stage own secrets: %w", err)
		}
	}
	// Wipe the cleartext copies - sealed bytes live on disk now.
	for i := range storeBytes {
		storeBytes[i] = 0
	}
	for i := range vaultBytes {
		vaultBytes[i] = 0
	}

	// Seal the passphrase under the machine+user key so ApplyPending
	// can decrypt the staged files at next start without prompting.
	// A stolen pending-restore/ directory alone is useless: without
	// the host machine, OpenForMachine() fails AEAD verify and the
	// staged files stay sealed.
	sealedPass, err := creds.SealForMachine([]byte(passphrase))
	if err != nil {
		return fmt.Errorf("backup: seal pending passphrase: %w", err)
	}
	readyJSON, err := json.Marshal(struct {
		Version             int    `json:"version"`
		StagedAt            string `json:"staged_at"`
		Source              string `json:"source"`
		SealedPassphraseB64 string `json:"sealed_passphrase_b64"`
		VaultOnly           bool   `json:"vault_only,omitempty"`
	}{
		Version:             2,
		StagedAt:            time.Now().UTC().Format(time.RFC3339),
		Source:              filepath.Base(srcPath),
		SealedPassphraseB64: base64Std.EncodeToString(sealedPass),
		VaultOnly:           vaultOnly,
	})
	if err != nil {
		return fmt.Errorf("backup: marshal ready: %w", err)
	}
	if err := atomicWrite(filepath.Join(pending, "READY"), readyJSON); err != nil {
		return fmt.Errorf("backup: ready flag: %w", err)
	}
	_ = os.Remove(filepath.Join(pending, stagingFlag))
	return nil
}

// ClearStaleStaging is called after a pull applied store and vault in
// place: the live profile is the synced one. A STAGING flag a failed stage
// left goes, and so does a pending vault-only stage of an earlier pull -
// applied at the next start it would put that older vault next to this
// newer store. A pending full restore (from a backup) stays.
//
// An error means a superseded vault stage is still pending: the caller
// must not report the pull as complete (the next start would apply it).
func ClearStaleStaging(storeDBPath string) error {
	stageMu.Lock()
	defer stageMu.Unlock()
	dir := filepath.Join(filepath.Dir(storeDBPath), PendingDir)
	raw, err := os.ReadFile(filepath.Join(dir, "READY"))
	switch {
	case err == nil:
		if !readyVaultOnly(raw) {
			return nil
		}
		if err := os.Remove(filepath.Join(dir, "READY")); err != nil {
			return fmt.Errorf("withdraw an earlier pull's pending vault: %w", err)
		}
		_ = os.Remove(filepath.Join(dir, "store.db.enc"))
		_ = os.Remove(filepath.Join(dir, "vault.enc.enc"))
		log.Printf("backup: withdrew an earlier pull's pending vault; this pull applied a newer one in place")
	case !os.IsNotExist(err):
		return fmt.Errorf("read the pending stage: %w", err)
	}
	// Without READY too: one that could not be removed is tried again.
	if err := os.Remove(filepath.Join(dir, ownFile)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove the copy of this machine's own secrets: %w", err)
	}
	removeStagingFlag(dir)
	_ = os.Remove(dir) // succeeds only if empty
	return nil
}

// ownFile holds this machine's own secrets next to a vault-only stage.
const ownFile = "own.sealed"

// StagedVault writes the vault of a pending vault-only stage to a file and
// returns its path (the caller removes it), so it can be applied without the
// restart. ErrNoStagedVault when none is pending.
func StagedVault(storeDBPath string) (string, error) {
	stageMu.Lock()
	defer stageMu.Unlock()
	dir := filepath.Join(filepath.Dir(storeDBPath), PendingDir)
	raw, err := os.ReadFile(filepath.Join(dir, "READY"))
	if os.IsNotExist(err) || err == nil && !readyVaultOnly(raw) {
		return "", ErrNoStagedVault
	}
	if err != nil {
		return "", err
	}
	sealed, _ := parseReadyFlag(raw)
	pass, err := creds.OpenForMachine(sealed)
	if err != nil {
		return "", fmt.Errorf("backup: unseal pending passphrase: %w", err)
	}
	blob, err := os.ReadFile(filepath.Join(dir, "vault.enc.enc"))
	if err != nil {
		return "", err
	}
	vault, err := openStaged(blob, string(pass))
	if err != nil {
		return "", fmt.Errorf("backup: decrypt staged vault: %w", err)
	}
	f, err := os.CreateTemp("", "ssh-tool-pulled-vault-*")
	if err != nil {
		return "", err
	}
	_, werr := f.Write(vault)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// UpdateStagedOwn replaces the own secrets of a pending vault-only stage;
// nothing happens without one.
func UpdateStagedOwn(storeDBPath string, own []byte) error {
	stageMu.Lock()
	defer stageMu.Unlock()
	dir := filepath.Join(filepath.Dir(storeDBPath), PendingDir)
	raw, err := os.ReadFile(filepath.Join(dir, "READY"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err != nil || !readyVaultOnly(raw) || len(own) == 0 {
		return nil
	}
	return atomicWrite(filepath.Join(dir, ownFile), own)
}

// ErrNoStagedVault: no pulled vault waits for its passphrase.
var ErrNoStagedVault = errors.New("no pulled vault is waiting")

// removeStagingFlag drops STAGING; a failure is logged, since the flag
// keeps auto-sync paused (StagePending) until it goes.
func removeStagingFlag(dir string) {
	if err := os.Remove(filepath.Join(dir, stagingFlag)); err != nil && !os.IsNotExist(err) {
		log.Printf("backup: remove %s (auto-sync stays paused until it goes): %v", stagingFlag, err)
	}
}

// stagingFlag marks a stage that started and has not finished. Older
// binaries never look at it; ApplyPending applies only READY.
const stagingFlag = "STAGING"

// StagePending reports a stage READY for the next start, or one that
// started and failed (STAGING left behind): either way the live profile
// is not what a push should send - its pulled secrets are not applied.
// A later successful pull stages again and clears it.
func StagePending(storeDBPath string) bool {
	dir := filepath.Join(filepath.Dir(storeDBPath), PendingDir)
	for _, f := range []string{"READY", stagingFlag} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// StageReady reports a stage the next start applies, unlike one that failed
// half-way: a restart does nothing about that.
func StageReady(storeDBPath string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(storeDBPath), PendingDir, "READY"))
	return err == nil
}

// liveStoreBytes is a consistent copy of the live store (VACUUM INTO).
func liveStoreBytes(storeDBPath string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "ssh-tool-stage-live-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "store.db")
	if err := sqliteSnapshot(storeDBPath, tmp); err != nil {
		return nil, fmt.Errorf("backup: copy live store: %w", err)
	}
	return os.ReadFile(tmp)
}

// PendingVaultOnly reports a pending stage that swaps only the vault (the
// store stays as it is, edits made since the stage included), so startup
// does not take the store for a freshly restored, already synced one.
func PendingVaultOnly(storeDBPath string) bool {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(storeDBPath), PendingDir, "READY"))
	return err == nil && readyVaultOnly(raw)
}

// sealStaged encrypts staged bytes with a per-stage key derived from
// the passphrase via a small Argon2 (we already verified the
// passphrase against the source backup, so this just turns it into a
// proper AEAD key). Returns the magic-prefixed nonce||salt||ct blob
// readStagedDecrypt expects.
func sealStaged(plaintext []byte, passphrase string) ([]byte, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(passphrase), salt, kdfTime, kdfMemKiB, kdfThreads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, plaintext, []byte("ssh-tool-pending-v1"))
	out := make([]byte, 0, len(salt)+len(nonce)+len(ct))
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// openStaged is sealStaged's inverse.
func openStaged(blob []byte, passphrase string) ([]byte, error) {
	const minLen = saltLen + 24 // saltLen + chacha20 nonce
	if len(blob) < minLen {
		return nil, errors.New("staged: blob too short")
	}
	salt := blob[:saltLen]
	rest := blob[saltLen:]
	key := argon2.IDKey([]byte(passphrase), salt, kdfTime, kdfMemKiB, kdfThreads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	ns := aead.NonceSize()
	nonce := rest[:ns]
	ct := rest[ns:]
	return aead.Open(nil, nonce, ct, []byte("ssh-tool-pending-v1"))
}

// ApplyPending swaps in staged files from <dataDir>/pending-restore/ if
// the READY flag is present. Call this before opening the SQLite store
// on each app startup. Returns true if a restore was applied.
//
// Both target files are required to be writable when called: the swap
// will happen before sql.Open, so no process is holding them yet.
//
// Staged files sit on disk encrypted with the same passphrase the
// user typed at Restore time. The passphrase itself is held in the
// READY flag, sealed under the machine+user key (creds.SealForMachine).
// A thief who steals just `pending-restore/` away from this machine
// can't decrypt anything; on this machine the startup decrypts and
// swaps without re-prompting.
func ApplyPending(storeDBPath, vaultEncPath string) (bool, error) {
	dataDir := filepath.Dir(storeDBPath)
	pending := filepath.Join(dataDir, PendingDir)
	flag := filepath.Join(pending, "READY")
	readyBytes, err := os.ReadFile(flag)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	stagedStore := filepath.Join(pending, "store.db.enc")
	stagedVault := filepath.Join(pending, "vault.enc.enc")
	legacyStore := filepath.Join(pending, "store.db")
	legacyVault := filepath.Join(pending, "vault.enc")

	if cutShort(readyBytes) {
		// Never written to its end: that stage failed (and said so), and the
		// live files are the ones to use. STAGING stays, as for any other.
		log.Printf("backup: the restore's flag is cut short, dropped; nothing was restored")
		if err := os.Remove(flag); err != nil {
			return false, fmt.Errorf("backup: drop the flag of a failed stage: %w", err)
		}
		return false, nil
	}

	// READY is JSON now: {sealed_passphrase, source, staged_at}.
	// Tolerate the legacy plaintext-info READY shape (no sealed
	// passphrase, staged files at the old names) just long enough
	// that a v0.24 -> v0.25 upgrade with a pending restore in
	// flight still applies - fall back to reading store.db /
	// vault.enc as raw bytes.
	sealed, sourceMissing := parseReadyFlag(readyBytes)
	if sourceMissing {
		// Legacy path: try old filenames + raw read.
		sb, sErr := os.ReadFile(legacyStore)
		vb, vErr := os.ReadFile(legacyVault)
		if sErr != nil || vErr != nil {
			return false, fmt.Errorf("backup: staged files unreadable (legacy READY)")
		}
		storeBytes := sb
		vaultBytes := vb
		if err := writePendingSwap(storeDBPath, vaultEncPath, storeBytes, vaultBytes); err != nil {
			return false, err
		}
	} else if swapped(readyBytes, stagedStore, stagedVault) {
		log.Printf("backup: the restore was applied already, finishing the cleanup")
	} else {
		// The encrypted staged files are the v2 shape's; a legacy READY
		// has none, so they are read only here. A vault-only stage has no
		// store: the live one stays.
		vaultOnly := readyVaultOnly(readyBytes)
		var storeBlob []byte
		if !vaultOnly {
			if storeBlob, err = os.ReadFile(stagedStore); err != nil {
				return false, fmt.Errorf("backup: staged store missing: %w", err)
			}
		}
		vaultBlob, err := os.ReadFile(stagedVault)
		if err != nil {
			return false, fmt.Errorf("backup: staged vault missing: %w", err)
		}
		passBytes, err := creds.OpenForMachine(sealed)
		if err != nil {
			return false, fmt.Errorf("backup: unseal pending passphrase (different machine?): %w", err)
		}
		passphrase := string(passBytes)
		// Wipe the decrypted passphrase after we're done.
		defer func() {
			for i := range passBytes {
				passBytes[i] = 0
			}
		}()

		vaultBytes, err := openStaged(vaultBlob, passphrase)
		if err != nil {
			return false, fmt.Errorf("backup: decrypt staged vault: %w", err)
		}
		if vaultOnly {
			// Before the vault: a stop in between leaves them next to the old
			// vault, which holds the same, and this runs again.
			if own, err := os.ReadFile(filepath.Join(pending, ownFile)); err == nil {
				if err := creds.InstallOwnAccounts(vaultEncPath, own); err != nil {
					return false, fmt.Errorf("backup: keep own secrets: %w", err)
				}
			} else if !os.IsNotExist(err) {
				return false, fmt.Errorf("backup: read own secrets: %w", err)
			}
			if err := writeVaultSwap(vaultEncPath, vaultBytes); err != nil {
				return false, err
			}
		} else {
			storeBytes, err := openStaged(storeBlob, passphrase)
			if err != nil {
				return false, fmt.Errorf("backup: decrypt staged store: %w", err)
			}
			if err := writePendingSwap(storeDBPath, vaultEncPath, storeBytes, vaultBytes); err != nil {
				return false, err
			}
			// The backup's accounts are what was asked for.
			if err := creds.DropOwnAccounts(vaultEncPath); err != nil {
				return false, fmt.Errorf("backup: %w", err)
			}
		}
	}

	// Sidecar is invalidated by the swap (different passphrase scope).
	_ = creds.DeleteSidecar(vaultEncPath)

	// READY goes first: with it gone the staged files are only leftovers, while
	// the other way round the next start would find a restore without its
	// files. One that stays would be applied again over what is changed from
	// now on, so that is an error, with everything still there to repeat it.
	if err := os.Remove(flag); err != nil {
		return false, fmt.Errorf("backup: the restore is applied, but its flag could not be removed: %w", err)
	}
	for _, f := range []string{stagedStore, stagedVault, legacyStore, legacyVault, filepath.Join(pending, ownFile)} {
		_ = os.Remove(f)
	}

	// Clean up staging dir (a STAGING left by a stop between READY and its
	// own removal goes too: the stage it marked is the one just applied).
	removeStagingFlag(pending)
	_ = os.Remove(pending) // succeeds only if empty
	return true, nil
}

// cutShort reports a READY whose write did not finish. Whole ones are JSON, or
// the "key=value" lines of old versions.
func cutShort(raw []byte) bool {
	s := bytes.TrimLeft(raw, "\x00 \t\r\n")
	return len(s) == 0 || s[0] == '{' && !json.Valid(raw)
}

// swapped reports a restore stopped after the swap: its staged store is gone,
// which earlier versions removed first and only then. A vault-only stage reads
// no store, so there it is the vault.
func swapped(ready []byte, stagedStore, stagedVault string) bool {
	need := stagedStore
	if readyVaultOnly(ready) {
		need = stagedVault
	}
	_, err := os.Stat(need)
	return os.IsNotExist(err)
}

// writePendingSwap is the file-system half of ApplyPending: clear
// existing live files (removing WAL/SHM siblings of the SQLite store
// first) and write the new bytes in their place.
func writePendingSwap(storeDBPath, vaultEncPath string, storeBytes, vaultBytes []byte) error {
	_ = os.Remove(storeDBPath + "-wal")
	_ = os.Remove(storeDBPath + "-shm")
	if err := os.Remove(storeDBPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backup: clear live store: %w", err)
	}
	if err := atomicWrite(storeDBPath, storeBytes); err != nil {
		return fmt.Errorf("backup: write store: %w", err)
	}
	return writeVaultSwap(vaultEncPath, vaultBytes)
}

// writeVaultSwap replaces the live vault file. atomicWrite renames over
// it (os.Rename replaces an existing file on every platform, Windows
// included), so a failed write leaves the old vault in place.
func writeVaultSwap(vaultEncPath string, vaultBytes []byte) error {
	if err := atomicWrite(vaultEncPath, vaultBytes); err != nil {
		return fmt.Errorf("backup: write vault: %w", err)
	}
	return nil
}

// readyVaultOnly reports a READY written by StageVaultOnly.
func readyVaultOnly(raw []byte) bool {
	var v struct {
		VaultOnly bool `json:"vault_only"`
	}
	return json.Unmarshal(raw, &v) == nil && v.VaultOnly
}

// parseReadyFlag returns (sealedPassphrase, sourceMissing). The new
// READY format is JSON {sealed_passphrase_b64, source, staged_at};
// the legacy v0.24 format was a plain "key=value" text block with
// no sealed passphrase. legacy=true tells the caller to fall back
// to raw-bytes staging.
func parseReadyFlag(raw []byte) ([]byte, bool) {
	type readyV2 struct {
		SealedPassphraseB64 string `json:"sealed_passphrase_b64"`
	}
	var v2 readyV2
	if err := json.Unmarshal(raw, &v2); err == nil && v2.SealedPassphraseB64 != "" {
		sealed, err := base64.StdEncoding.DecodeString(v2.SealedPassphraseB64)
		if err == nil {
			return sealed, false
		}
	}
	return nil, true
}

// List returns the backups found in <dataDir>/backups/ sorted newest
// first. Pre-restore snapshot dirs are skipped.
func List(dataDir string) ([]Info, error) {
	dir := filepath.Join(dataDir, backupDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.HasSuffix(e.Name(), backupExt) {
			continue
		}
		// Pre-restore safety snapshots use the same envelope format
		// but live under a reserved name prefix; hide them from the
		// regular "your backups" list so users don't confuse them
		// with intentional backups.
		if strings.HasPrefix(e.Name(), snapshotDir+"-") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{
			Path:      filepath.Join(dir, e.Name()),
			Filename:  e.Name(),
			Size:      fi.Size(),
			CreatedAt: fi.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// DefaultDir returns the conventional backups subdirectory inside dataDir.
func DefaultDir(dataDir string) string { return filepath.Join(dataDir, backupDir) }

// SuggestedFilename builds the canonical "ssh-tool-backup-<ts>.sshtool-backup" name.
func SuggestedFilename(now time.Time) string {
	return fmt.Sprintf("ssh-tool-backup-%s%s", now.UTC().Format("20060102-150405"), backupExt)
}

// ---------- internals ----------

// buildHeader serialises the per-file metadata (magic, kdf params,
// salt, nonce lengths and values) into a single byte slice that is
// then used both as the on-disk prefix AND as AEAD additional data
// at Seal/Open time. Keeping a single canonical encoding for both
// purposes means a tamper of any byte breaks the AEAD tag - there
// is no "header-only" parse path that touches Argon2 before we've
// authenticated the params.
func buildHeader(salt, nonce []byte, t, mem uint32, threads uint8) []byte {
	out := make([]byte, 0, len(magic)+1+len(salt)+4+4+1+1+len(nonce))
	out = append(out, []byte(magic)...)
	out = append(out, byte(len(salt)))
	out = append(out, salt...)
	out = append(out, u32be(t)...)
	out = append(out, u32be(mem)...)
	out = append(out, threads)
	out = append(out, byte(len(nonce)))
	out = append(out, nonce...)
	return out
}

func writeBackupRaw(w io.Writer, header, ct []byte) error {
	if _, err := w.Write(header); err != nil {
		return err
	}
	if _, err := w.Write(ct); err != nil {
		return err
	}
	return nil
}

func decodeAndDecrypt(raw []byte, passphrase string) (*Envelope, error) {
	if len(raw) < len(magic)+1+saltLen+4+4+1+1+nonceLen+chacha20poly1305.Overhead {
		return nil, errors.New("backup: file too short")
	}
	off := 0
	// Allow v1 (legacy nil-AAD) or v2 (header-as-AAD). Both share
	// the same layout from this point on; only the AAD differs.
	useAAD := true
	switch {
	case len(raw) >= len(magic) && string(raw[off:off+len(magic)]) == magic:
		// v2
	case len(raw) >= len(legacyMagic) && string(raw[off:off+len(legacyMagic)]) == legacyMagic:
		useAAD = false
	default:
		return nil, errors.New("backup: bad magic")
	}
	off += len(magic)
	if int(raw[off]) != saltLen {
		return nil, errors.New("backup: bad salt len")
	}
	off++
	salt := raw[off : off+saltLen]
	off += saltLen
	t := u32beDecode(raw[off : off+4])
	off += 4
	mem := u32beDecode(raw[off : off+4])
	off += 4
	threads := raw[off]
	off++
	if int(raw[off]) != nonceLen {
		return nil, errors.New("backup: bad nonce len")
	}
	off++
	nonce := raw[off : off+nonceLen]
	off += nonceLen
	ct := raw[off:]
	// The header on disk is raw[0:off]. For v2 files use it
	// verbatim as AAD - any tampering (param flip, nonce swap,
	// magic bump) will fail the AEAD tag check below. v1 files
	// were sealed with nil AAD so we keep that for backwards
	// compatibility while urging users to re-create those backups
	// under v2.
	var header []byte
	if useAAD {
		header = raw[0:off]
	}

	// Sanity-bound the KDF params BEFORE deriving - even though the
	// AAD check will reject a tampered file, that check happens
	// after Argon2 has already run, so a hostile m=1<<31 could OOM
	// us first. These bounds are well above what Create writes and
	// well below anything dangerous on a desktop.
	if t == 0 || t > 16 {
		return nil, errors.New("backup: kdf time out of range")
	}
	if mem < 8 || mem > 1024*1024 { // 8 KiB .. 1 GiB
		return nil, errors.New("backup: kdf memory out of range")
	}
	if threads == 0 || threads > 16 {
		return nil, errors.New("backup: kdf threads out of range")
	}

	key := argon2.IDKey([]byte(passphrase), salt, t, mem, threads, keyLen)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	pt, err := aead.Open(nil, nonce, ct, header)
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	var env Envelope
	if err := json.Unmarshal(pt, &env); err != nil {
		return nil, fmt.Errorf("backup: envelope parse: %w", err)
	}
	if env.Version != currentVer {
		return nil, fmt.Errorf("backup: unsupported envelope version %d", env.Version)
	}
	return &env, nil
}

func sqliteSnapshot(srcPath, destPath string) error {
	db, err := sql.Open("sqlite", srcPath)
	if err != nil {
		return err
	}
	defer db.Close()
	// VACUUM INTO requires the target to NOT exist; the caller already
	// removed it but be defensive.
	_, err = db.Exec(fmt.Sprintf("VACUUM INTO %s", quoteSQLString(destPath)))
	return err
}

func quoteSQLString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync() // the name must not reach the disk before the content
	}
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func b64(b []byte) string {
	return base64Std.EncodeToString(b)
}

func unb64(s string) ([]byte, error) {
	return base64Std.DecodeString(s)
}

func sha256hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func u32be(v uint32) []byte {
	return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}

func u32beDecode(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// Extract decrypts an encrypted backup/sync envelope into two temp
// files (store.db, vault.enc) WITHOUT staging or swapping anything.
// Used by the live sync-pull path, which mirrors the store and merges
// the vault into the running app instead of replacing files on disk.
// Caller owns the returned temp files and must remove them.
//
// Checksums are verified exactly as in Restore - a corrupt or tampered
// envelope is rejected before the caller touches its contents.
func Extract(srcPath, passphrase string) (storeTmp, vaultTmp string, err error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return "", "", err
	}
	env, err := decodeAndDecrypt(raw, passphrase)
	if err != nil {
		return "", "", err
	}
	storeBytes, err := unb64(env.StoreDBB64)
	if err != nil {
		return "", "", fmt.Errorf("backup: store b64: %w", err)
	}
	vaultBytes, err := unb64(env.VaultEncB64)
	if err != nil {
		return "", "", fmt.Errorf("backup: vault b64: %w", err)
	}
	if sha256hex(storeBytes) != env.StoreSHA256 {
		return "", "", errors.New("backup: store checksum mismatch")
	}
	if sha256hex(vaultBytes) != env.VaultSHA256 {
		return "", "", errors.New("backup: vault checksum mismatch")
	}

	sf, err := os.CreateTemp("", "ssh-tool-pull-store-*.db")
	if err != nil {
		return "", "", err
	}
	storeTmp = sf.Name()
	_, werr := sf.Write(storeBytes)
	_ = sf.Close()
	if werr != nil {
		os.Remove(storeTmp)
		return "", "", werr
	}

	vf, err := os.CreateTemp("", "ssh-tool-pull-vault-*.enc")
	if err != nil {
		os.Remove(storeTmp)
		return "", "", err
	}
	vaultTmp = vf.Name()
	_, werr = vf.Write(vaultBytes)
	_ = vf.Close()
	if werr != nil {
		os.Remove(storeTmp)
		os.Remove(vaultTmp)
		return "", "", werr
	}
	return storeTmp, vaultTmp, nil
}
