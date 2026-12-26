package creds

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"

	"ssh-tool/internal/store"
)

// Vault facade orchestrates two storage layers consulted in order:
//
//	1. memory mirror - process-lifetime cache, populated on every Put;
//	                   cleared on Lock so a locked vault has no plaintext
//	2. file vault    - XChaCha20-Poly1305 encrypted disk store; persistent
//	                   across restarts. Requires the master passphrase
//	                   (typed by user or recovered from the machine-bound
//	                   sidecar) to be unlocked.
//
// Reads cascade memory -> file vault on miss. Writes hit memory + file.
// The OS keychain is intentionally NOT used as a per-secret store: it
// would silently bypass Lock() because Windows / macOS keep their stores
// unlocked for the duration of the user's login session.

// Vault is a process-wide singleton (constructed once in app.go).
type Vault struct {
	ownChanged func()                     // see OnOwnChange; under mu
	ownTaken   func(before, after string) // see OnOwnTaken
	unlockMu   sync.Mutex                 // one unlock at a time, waiting accounts included
	gen        uint64                     // moves when the file's contents are replaced; under mu
	mu         sync.Mutex
	// memory mirrors decrypted secrets as []byte so Lock() can
	// scrub them in place before GC. string values would be
	// immutable on the Go heap with no wipe path; bytes give us
	// an actual zero step that defeats opportunistic heap reads
	// from a crash dump or coredump.
	memory map[string][]byte
	file   *UnlockedVault // nil when locked
	path   string         // file vault path on disk
}

// NewVault constructs an empty vault facade. Call SetPath then optionally
// AutoUnlock / Init / Unlock before storing secrets.
func NewVault() *Vault {
	return &Vault{memory: map[string][]byte{}}
}

// wipeBytes overwrites a buffer in place with zeros. Callers
// hold the only reference at the call site; after this returns the
// underlying memory contains no plaintext until the GC reclaims it.
func wipeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// SetPath sets the file vault location. Idempotent.
func (v *Vault) SetPath(path string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.path = path
}

// VaultPath returns the configured path.
func (v *Vault) VaultPath() string { return v.path }

// DefaultPath returns the platform path next to the store.
func DefaultPath() string {
	return filepath.Join(store.DataDir(), "vault.enc")
}

// Status reports whether a vault file exists and whether we have it unlocked.
type StatusKind string

const (
	StatusNotInitialized StatusKind = "not_initialized"
	StatusLocked         StatusKind = "locked"
	StatusUnlocked       StatusKind = "unlocked"
)

type Status struct {
	Kind                StatusKind `json:"state"`
	AutoUnlockAvailable bool       `json:"auto_unlock_available,omitempty"`
	// SidecarStrength reports how strongly an existing auto-unlock sidecar is
	// bound to this machine ("strong" | "weak" | "none"). "weak" means the v1
	// format whose key derivation can fall back to the hostname; the UI warns
	// on it. Empty when no sidecar / not applicable.
	SidecarStrength string `json:"sidecar_strength,omitempty"`
}

func (v *Vault) Status() Status {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file != nil {
		return Status{
			Kind:            StatusUnlocked,
			SidecarStrength: string(SidecarStrength(v.path)),
		}
	}
	if !FileExists(v.path) {
		return Status{Kind: StatusNotInitialized}
	}
	return Status{
		Kind:                StatusLocked,
		AutoUnlockAvailable: SidecarExists(v.path),
		SidecarStrength:     string(SidecarStrength(v.path)),
	}
}

// Init creates a new file vault, optionally writing the auto-unlock sidecar.
func (v *Vault) Init(passphrase string, rememberOnMachine bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	uv, err := InitVault(v.path, passphrase)
	if err != nil {
		return err
	}
	v.file = uv
	if rememberOnMachine {
		// Best-effort; failure logged via caller's tracing.
		_ = WriteSidecar(v.path, passphrase)
	}
	return nil
}

// Unlock opens an existing vault file.
func (v *Vault) Unlock(passphrase string, rememberOnMachine bool) error {
	v.unlockMu.Lock()
	defer v.unlockMu.Unlock()
	v.mu.Lock()
	defer v.mu.Unlock()
	uv, err := UnlockVault(v.path, passphrase)
	if err != nil {
		return err
	}
	if v.file != nil {
		// Unlocked already: a save may have reached the file after that read.
		v.file.retire()
		v.file = nil
		if uv, err = UnlockVault(v.path, passphrase); err != nil {
			v.wipeMemory() // locked now, and that holds no plaintext
			return err
		}
	}
	if err := v.takeOwn(uv); err != nil {
		log.Printf("vault: this machine's own secrets are not back yet, the next unlock tries again: %v", err)
	}
	v.file = uv
	if rememberOnMachine {
		_ = WriteSidecar(v.path, passphrase)
	}
	return nil
}

// AutoUnlock attempts to read the sidecar and unlock the vault with the
// stored passphrase. Returns (true, nil) on success, (false, nil) if the
// sidecar is missing, or (false, err) on read/decrypt errors.
func (v *Vault) AutoUnlock() (bool, error) {
	v.unlockMu.Lock()
	defer v.unlockMu.Unlock()
	v.mu.Lock()
	if v.file != nil {
		v.mu.Unlock()
		return true, nil
	}
	if !FileExists(v.path) {
		v.mu.Unlock()
		return false, nil
	}
	v.mu.Unlock()

	pass, err := ReadSidecar(v.path)
	if err != nil {
		return false, err
	}
	if pass == "" {
		return false, nil
	}
	uv, err := UnlockVault(v.path, pass)
	if err != nil {
		return false, err
	}
	if err := v.takeOwn(uv); err != nil {
		log.Printf("vault: this machine's own secrets are not back yet, the next unlock tries again: %v", err)
	}
	v.mu.Lock()
	v.file = uv
	v.mu.Unlock()
	return true, nil
}

// ChangePassphrase rotates the master passphrase of the file vault.
// The vault must be currently unlocked. The OLD passphrase is verified
// by attempting a full UnlockVault before mutating anything, defending
// against a stale in-memory key (e.g. machine sidecar drift). On
// success the sidecar (if present) is refreshed with the new
// passphrase so AutoUnlock keeps working.
func (v *Vault) ChangePassphrase(oldPassphrase, newPassphrase string) error {
	v.mu.Lock()
	file := v.file
	path := v.path
	v.mu.Unlock()
	if file == nil {
		return errors.New("vault is locked")
	}
	if newPassphrase == "" {
		return errors.New("new passphrase is empty")
	}
	// Verify old passphrase against the on-disk file independently of
	// the in-memory key.
	if _, err := UnlockVault(path, oldPassphrase); err != nil {
		return err
	}
	if err := file.ChangePassphrase(newPassphrase); err != nil {
		return err
	}
	if SidecarExists(path) {
		_ = WriteSidecar(path, newPassphrase)
	}
	return nil
}

// Lock forgets the derived file key and wipes the in-memory plaintext
// cache, so subsequent Get() calls must come through a fresh unlock.
// Pass forgetSidecar=true to also delete the auto-unlock file.
//
// Each cached secret is zeroed in place before the map entry is
// dropped. The GC will still eventually reclaim the buffer, but until
// then a crash dump / coredump from an attacker with file access will
// see zeros, not the plaintext credential. The file vault wrapper is
// nilled out so any held reference can't keep the derived AEAD key
// alive past Lock().
func (v *Vault) Lock(forgetSidecar bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file != nil {
		v.file.retire()
	}
	v.file = nil
	v.wipeMemory()
	if forgetSidecar {
		_ = DeleteSidecar(v.path)
	}
}

// wipeMemory drops the mirror. Call with mu held.
func (v *Vault) wipeMemory() {
	for k, b := range v.memory {
		wipeBytes(b)
		delete(v.memory, k)
	}
}

// Put writes the secret to the file vault and mirrors it in memory.
// Refuses to write when the vault is locked: otherwise a secret typed
// into a credential form would live only in process memory, vanish on
// the next restart, and silently leak the user's expectation that
// "saved" means "persisted on disk".
func (v *Vault) Put(account, secret string) error { return v.put(account, secret, true) }

// PutUntold is Put without telling OnOwnChange, for what goes with a pending
// vault itself.
func (v *Vault) PutUntold(account, secret string) error { return v.put(account, secret, false) }

func (v *Vault) put(account, secret string, tell bool) error {
	v.mu.Lock()
	file := v.file
	v.mu.Unlock()

	if file == nil {
		return errors.New("vault is locked; unlock it before saving secrets")
	}
	if isVaultMachineLocalAccount(account) {
		if err := v.settleOwn(); err != nil {
			return err
		}
	}
	v.mu.Lock()
	gen := v.gen
	v.mu.Unlock()
	if err := file.Put(account, secret); err != nil {
		if errors.Is(err, errRetired) && v.replaced(file) {
			return v.put(account, secret, tell)
		}
		return err
	}
	if tell {
		defer v.tellOwnChange(account)
	}
	v.mu.Lock()
	// Taken over by a pulled vault, or locked (or relocked), while the file write ran: Lock wiped the
	// mirror, and a locked vault must not hold plaintext.
	if v.gen != gen {
		// Contents replaced around this write: the next read takes the file's.
		if prev, ok := v.memory[account]; ok {
			wipeBytes(prev)
			delete(v.memory, account)
		}
	} else if v.file == file {
		if prev, ok := v.memory[account]; ok {
			wipeBytes(prev)
		}
		v.memory[account] = []byte(secret)
	}
	v.mu.Unlock()
	return nil
}

// replaced reports that the vault is unlocked again through another instance
// than file: a write file refused belongs there.
func (v *Vault) replaced(file *UnlockedVault) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.file != nil && v.file != file
}

// PutEphemeral stores a secret in the in-memory mirror only, never on disk.
//
// For material the app can always regenerate but should not have to: an
// opkssh certificate is the case this exists for. Put refuses while the
// vault is locked (correctly - a secret the user typed must not silently
// live only in RAM), but a cert obtained from an interactive browser login
// is different. Dropping it means the NEXT connect sharing that credential
// opens the browser again, so connecting a folder of hosts with a locked
// vault asked the user to sign in once per host.
//
// Ephemeral entries are indistinguishable from cached ones to Get, and are
// lost on restart - which is the correct lifetime for something the vault
// was not able to persist.
func (v *Vault) PutEphemeral(account, secret string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if prev, ok := v.memory[account]; ok {
		wipeBytes(prev)
	}
	v.memory[account] = []byte(secret)
}

// Get consults memory then the file vault. Returns ("", false, nil) when
// the secret isn't stored or when the vault is locked and the value isn't
// in the memory mirror.
func (v *Vault) Get(account string) (string, bool, error) {
	if isVaultMachineLocalAccount(account) && OwnAccountsWaiting(v.path) && v.Status().Kind == StatusUnlocked {
		if err := v.settleOwn(); err != nil {
			return "", false, err
		}
	}
	v.mu.Lock()
	if b, ok := v.memory[account]; ok {
		// Copy to a fresh string so a later wipeBytes on the
		// cached buffer can't reach into the caller's hand.
		s := string(b)
		v.mu.Unlock()
		return s, true, nil
	}
	file, gen := v.file, v.gen
	v.mu.Unlock()

	if file == nil {
		return "", false, nil
	}
	s, ok, err := file.Get(account)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	v.mu.Lock()
	// The same check as Put: no caching into a vault locked meanwhile, nor
	// of a value read before its contents were replaced.
	if v.file == file && v.gen == gen {
		v.memory[account] = []byte(s)
	}
	v.mu.Unlock()
	return s, true, nil
}

// Seal encrypts arbitrary bytes with the unlocked vault's data key, for at-rest
// caches too large for the account store (e.g. a Bitwarden sync payload). Errors
// when the vault is locked.
func (v *Vault) Seal(plaintext []byte) ([]byte, error) {
	v.mu.Lock()
	file := v.file
	v.mu.Unlock()
	if file == nil {
		return nil, errors.New("vault is locked; unlock it before sealing data")
	}
	return file.SealBlob(plaintext)
}

// Open reverses Seal.
func (v *Vault) Open(sealed []byte) ([]byte, error) {
	v.mu.Lock()
	file := v.file
	v.mu.Unlock()
	if file == nil {
		return nil, errors.New("vault is locked; unlock it before opening data")
	}
	return file.OpenBlob(sealed)
}

// Delete removes from memory and the file vault (if unlocked).
func (v *Vault) Delete(account string) error {
	v.mu.Lock()
	delete(v.memory, account)
	file := v.file
	v.mu.Unlock()

	if file == nil {
		return nil
	}
	if isVaultMachineLocalAccount(account) {
		if err := v.settleOwn(); err != nil {
			return err
		}
	}
	if err := v.deleteFrom(file, account); err != nil {
		return err
	}
	v.tellOwnChange(account)
	return nil
}

// deleteFrom removes account through file, or through the instance that took
// its place meanwhile. Locked meanwhile it is an error, not the no-op of a
// vault that was locked from the start: the account is still stored.
func (v *Vault) deleteFrom(file *UnlockedVault, account string) error {
	for {
		err := file.Delete(account)
		if !errors.Is(err, errRetired) {
			return err
		}
		v.mu.Lock()
		next := v.file
		delete(v.memory, account)
		v.mu.Unlock()
		if next == nil || next == file {
			return err
		}
		file = next
	}
}

// VaultAccountKey is the canonical "current value" account name for a
// credential. Mirrors the Rust vault::current_key.
func VaultAccountKey(credentialID string) string {
	return "cred:" + credentialID
}

// PassphraseAccountKey is the account name for an encrypted-key's passphrase
// (stored separately so the key file and passphrase don't share an entry).
func PassphraseAccountKey(credentialID string) string {
	return "cred:" + credentialID + ":passphrase"
}

// MergeSnapshotVault adopts the secrets from a pulled snapshot's
// vault file into THIS (live, unlocked) vault, re-encrypting each
// secret under the local key. This is the live sync-pull path: no
// file swap, no restart, the running vault just gains/updates the
// other machine's entries.
//
// srcVaultPath is the snapshot's vault.enc, sealed under the SOURCE
// machine's vault passphrase. For a single-user setup that's the same
// passphrase, so the caller tries the local passphrase first; if it
// doesn't open the source (different passphrase across machines), this
// returns ErrWrongPassphrase and the caller falls back to a staged
// restart instead of prompting.
//
// Mirror semantics: every source account is Put (re-encrypted local);
// local accounts absent from the source are deleted. Machine-local
// accounts (isVaultMachineLocalAccount) are skipped in BOTH directions:
// a pull neither deletes this machine's nor adopts the source's. That
// matters for anything that rotates: a catalog refresh token is single
// use, and adopting this machine's own token back from an older snapshot
// would present a used token and end the session at the server. The live
// vault must be unlocked.
func (v *Vault) MergeSnapshotVault(srcVaultPath, srcPassphrase string) error {
	v.mu.Lock()
	live := v.file
	v.mu.Unlock()
	if live == nil {
		return errors.New("vault is locked; unlock before merging a pulled profile")
	}

	src, err := UnlockVault(srcVaultPath, srcPassphrase)
	if err != nil {
		return err // ErrWrongPassphrase -> caller falls back to restart
	}

	srcAccounts := src.Accounts()
	want := make(map[string]bool, len(srcAccounts))
	for _, acct := range srcAccounts {
		want[acct] = true
		if isVaultMachineLocalAccount(acct) {
			continue
		}
		secret, ok, gerr := src.Get(acct)
		if gerr != nil || !ok {
			continue
		}
		if err := v.Put(acct, secret); err != nil {
			return err
		}
	}

	// Delete local secrets the source doesn't have, except machine-local
	// sync keys (never stored as vault accounts today, but guard anyway).
	// A delete that did not reach the disk fails the merge: reported as done,
	// the secret would come back at the next unlock and go out with the next
	// push. The next pull runs the merge again.
	for _, acct := range live.Accounts() {
		if want[acct] || isVaultMachineLocalAccount(acct) {
			continue
		}
		if err := v.Delete(acct); err != nil {
			return err
		}
	}
	return nil
}

// isVaultMachineLocalAccount guards accounts that a pulled profile must
// neither wipe nor overwrite: the sync passphrase and storage logins,
// every catalog refresh token (CatalogTokenAccount), and the secrets of
// the KeePass databases and Bitwarden / Vaultwarden servers registered on
// this machine (their registrations stay on each machine, so a pull from
// a machine without them must not delete their master passwords here).
func isVaultMachineLocalAccount(account string) bool {
	// Every way this machine reaches the sync storage: the settings that go
	// with them stay on each machine too, and one machine may use a key where
	// another has a password or its own sign-in.
	if strings.HasPrefix(account, "sync:") {
		return true
	}
	return isFingerprintLocalAccount(account)
}

// StagedPhraseAccount is the passphrase of a pulled snapshot whose vault waits:
// the sync passphrase may be another one by the time it is applied.
const StagedPhraseAccount = "sync:staged_passphrase"

// isFingerprintLocalAccount are the accounts the change signal leaves out. Its
// own, older list: widening it would make every synced profile look changed
// after an update.
func isFingerprintLocalAccount(account string) bool {
	switch account {
	case "sync:webdav_password", "sync:passphrase", StagedPhraseAccount: // the last one is new, so nothing changes for it
		return true
	}
	for _, p := range machineLocalPrefixes {
		if strings.HasPrefix(account, p) {
			return true
		}
	}
	return false
}

var machineLocalPrefixes = []string{catalogTokenPrefix, "keepass:", "bitwarden:"}

const catalogTokenPrefix = "catalog-token:"

// CatalogTokenAccount is the vault account holding this machine's refresh
// token for one catalog. Each machine signs in on its own: the token
// rotates on every use and a reused one ends the session, so it must never
// travel through profile sync (see MergeSnapshotVault). The machine part
// is a hash, so the raw machine id never lands in the vault (it is also
// the auto-unlock sidecar's key input).
func CatalogTokenAccount(catalogID string) string {
	return catalogTokenPrefix + catalogID + ":" + catalogMachineTag()
}

// HasStored reports whether account holds a non-empty secret: "yes",
// "no", or "unknown" while the vault is locked. One step under the vault
// lock, so a lock in between cannot turn "unknown" into "no".
func (v *Vault) HasStored(account string) string {
	if isVaultMachineLocalAccount(account) && OwnAccountsWaiting(v.path) {
		return "unknown" // the file still holds the other machine's
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return "unknown"
	}
	s, ok, err := v.file.Get(account)
	if err != nil {
		return "unknown"
	}
	if ok && s != "" {
		return "yes"
	}
	return "no"
}

// DeleteStored removes account from the file vault and memory, and fails
// while the vault is locked (Delete then only clears the memory copy and
// the stored entry would come back with the next unlock). The check and
// the delete are one step: a lock in between cannot make it a no-op.
func (v *Vault) DeleteStored(account string) error {
	if isVaultMachineLocalAccount(account) && v.Status().Kind == StatusUnlocked {
		if err := v.settleOwn(); err != nil {
			return err
		}
	}
	if err := v.deleteStored(account); err != nil {
		return err
	}
	v.tellOwnChange(account)
	return nil
}

func (v *Vault) deleteStored(account string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return errors.New("vault is locked; unlock it to remove a saved secret")
	}
	if b, ok := v.memory[account]; ok {
		wipeBytes(b)
	}
	delete(v.memory, account)
	return v.file.Delete(account)
}

// DynPasswordAccount is the vault account of the password remembered for
// one dynamic-inventory host (typed at the connect prompt with Save
// ticked), keyed like its other remembered settings: the folder and the
// provider's stable id, so a refresh keeps it.
func DynPasswordAccount(folderID, externalID string) string {
	return DynPasswordPrefix(folderID) + externalID
}

// DynPasswordPrefix matches every remembered password of one dynamic
// folder, for pruning hosts the provider no longer lists.
func DynPasswordPrefix(folderID string) string {
	return "dyn_pass:" + folderID + ":"
}

// AccountsWithPrefix lists the stored accounts starting with prefix; nil
// while the vault is locked.
func (v *Vault) AccountsWithPrefix(prefix string) []string {
	v.mu.Lock()
	file := v.file
	v.mu.Unlock()
	if file == nil {
		return nil
	}
	var out []string
	for _, acct := range file.Accounts() {
		if strings.HasPrefix(acct, prefix) {
			out = append(out, acct)
		}
	}
	return out
}

// CatalogTokenAccountPrefix matches every machine's token account for one
// catalog, for cleanup when the catalog is removed.
func CatalogTokenAccountPrefix(catalogID string) string {
	return catalogTokenPrefix + catalogID + ":"
}

func catalogMachineTag() string {
	h := sha256.Sum256([]byte("ssh-tool catalog token|" + StableMachineID()))
	return hex.EncodeToString(h[:8])
}
