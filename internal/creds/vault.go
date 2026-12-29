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
	// rev counts the writes to each account, so that a read from the file does
	// not put its value into memory over what was saved while it ran.
	rev  map[string]uint64
	file *UnlockedVault // nil when locked
	path string         // file vault path on disk
}

// NewVault constructs an empty vault facade. Call SetPath then optionally
// AutoUnlock / Init / Unlock before storing secrets.
func NewVault() *Vault {
	return &Vault{memory: map[string][]byte{}, rev: map[string]uint64{}}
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
// passphrase so AutoUnlock keeps working. When that fails the sidecar goes:
// notRemembered then says why, and the rotation itself is done.
func (v *Vault) ChangePassphrase(oldPassphrase, newPassphrase string) (notRemembered, err error) {
	v.mu.Lock()
	file := v.file
	path := v.path
	v.mu.Unlock()
	if file == nil {
		return nil, errors.New("vault is locked")
	}
	if newPassphrase == "" {
		return nil, errors.New("new passphrase is empty")
	}
	// Verify old passphrase against the on-disk file independently of
	// the in-memory key.
	if _, err := UnlockVault(path, oldPassphrase); err != nil {
		return nil, err
	}
	if err := file.ChangePassphrase(newPassphrase); err != nil {
		return nil, err
	}
	if SidecarExists(path) {
		if err := WriteSidecar(path, newPassphrase); err != nil {
			return errors.Join(err, DeleteSidecar(path)), nil
		}
	}
	return nil, nil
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
//
// The error is about the sidecar alone: the vault is locked then too, but the
// next launch would open it without the passphrase.
func (v *Vault) Lock(forgetSidecar bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file != nil {
		v.file.retire()
	}
	v.file = nil
	v.wipeMemory()
	if forgetSidecar {
		return DeleteSidecar(v.path)
	}
	return nil
}

// wipeMemory drops the mirror. Call with mu held.
func (v *Vault) wipeMemory() {
	for k, b := range v.memory {
		wipeBytes(b)
		delete(v.memory, k)
	}
}

// uncache drops one account from the mirror. Call with mu held.
func (v *Vault) uncache(account string) {
	if b, ok := v.memory[account]; ok {
		wipeBytes(b)
		delete(v.memory, account)
	}
}

// Put writes the secret to the file vault and mirrors it in memory.
// Refuses to write when the vault is locked: otherwise a secret typed
// into a credential form would live only in process memory, vanish on
// the next restart, and silently leak the user's expectation that
// "saved" means "persisted on disk".
func (v *Vault) Put(account, secret string) error {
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
	gen, rev := v.gen, v.rev[account]
	v.mu.Unlock()
	if err := file.Put(account, secret); err != nil {
		if errors.Is(err, errRetired) && v.replaced(file) {
			return v.Put(account, secret)
		}
		return err
	}
	defer v.tellOwnChange(account)
	v.mu.Lock()
	// Taken over by a pulled vault, or locked (or relocked), while the file write ran: Lock wiped the
	// mirror, and a locked vault must not hold plaintext.
	if v.gen != gen || v.rev[account] != rev {
		// Contents replaced around this write, or another write to the same
		// account: which one the file ended with, the next read finds out.
		v.uncache(account)
	} else if v.file == file {
		v.uncache(account)
		v.memory[account] = []byte(secret)
	}
	v.rev[account]++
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
	v.uncache(account)
	v.memory[account] = []byte(secret)
	v.rev[account]++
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
	v.mu.Unlock()
	s, ok, keep, err := v.readFile(account)
	if err != nil || !ok {
		return "", false, err
	}
	keep()
	return s, true, nil
}

// readFile reads account past the mirror. keep mirrors the value, unless the
// vault was locked, its contents replaced or the account written since.
func (v *Vault) readFile(account string) (s string, ok bool, keep func(), err error) {
	v.mu.Lock()
	file, gen, rev := v.file, v.gen, v.rev[account]
	v.mu.Unlock()
	if file == nil {
		return "", false, nil, nil
	}
	if s, ok, err = file.Get(account); err != nil || !ok {
		return "", false, nil, err
	}
	return s, true, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.file == file && v.gen == gen && v.rev[account] == rev {
			v.uncache(account)
			v.memory[account] = []byte(s)
		}
	}, nil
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
	v.uncache(account)
	v.rev[account]++
	file := v.file
	v.mu.Unlock()

	if file == nil {
		return nil
	}
	// Again once it is gone from the file: a read in between found it there.
	defer func() {
		v.mu.Lock()
		v.uncache(account)
		v.rev[account]++
		v.mu.Unlock()
	}()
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
		v.uncache(account)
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
// Mirror semantics: every source account is taken (re-encrypted local), and
// the accounts in had - those this vault held when the pull began - go when
// the source lacks them. One saved since then is not the pull's to remove.
// Machine-local accounts (isVaultMachineLocalAccount) are skipped in BOTH
// directions: a pull neither deletes this machine's nor adopts the source's.
// That matters for anything that rotates: a catalog refresh token is single
// use, and adopting this machine's own token back from an older snapshot
// would present a used token and end the session at the server.
//
// It is one write to the file: locked meanwhile or a full disk, the vault
// stays as it was and the merge fails, so the pull is not taken for done.
func (v *Vault) MergeSnapshotVault(srcVaultPath, srcPassphrase string, had []string) error {
	src, err := UnlockVault(srcVaultPath, srcPassphrase)
	if err != nil {
		return err // ErrWrongPassphrase -> caller falls back to restart
	}
	take := map[string]string{}
	inSource := map[string]bool{}
	for _, acct := range src.Accounts() {
		inSource[acct] = true
		if isVaultMachineLocalAccount(acct) {
			continue
		}
		secret, ok, err := src.Get(acct)
		if err != nil {
			// One damaged entry over there must not end syncing; what is here
			// under that name stays.
			log.Printf("vault: the pulled %s cannot be read, left as it is here: %v", acct, err)
		} else if ok {
			take[acct] = secret
		}
	}
	var drop []string
	for _, acct := range had {
		if !inSource[acct] && !isVaultMachineLocalAccount(acct) {
			drop = append(drop, acct)
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return errors.New("vault is locked; unlock before merging a pulled profile")
	}
	if err := v.file.merge(take, drop); err != nil {
		return err
	}
	v.gen++
	for acct := range take {
		v.uncache(acct)
	}
	for _, acct := range drop {
		v.uncache(acct)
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

// isFingerprintLocalAccount are the accounts the change signal leaves out. Its
// own, older list: widening it would make every synced profile look changed
// after an update.
func isFingerprintLocalAccount(account string) bool {
	switch account {
	case "sync:webdav_password", "sync:passphrase":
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
	v.uncache(account)
	v.rev[account]++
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

// Accounts lists the stored accounts; nil while the vault is locked.
func (v *Vault) Accounts() []string { return v.AccountsWithPrefix("") }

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
