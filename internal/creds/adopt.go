package creds

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
)

// AdoptSnapshotVault makes the vault of a pulled snapshot this machine's own,
// its passphrase included: the newer profile carries a new passphrase, and
// that one counts from here on. The accounts that belong to this machine
// (isVaultMachineLocalAccount) stay, and the snapshot's are not taken. One
// file write, so a failure leaves the vault as it was. ErrWrongPassphrase when
// passphrase does not open the snapshot.
func (v *Vault) AdoptSnapshotVault(srcVaultPath, passphrase string) error {
	src, err := UnlockVault(srcVaultPath, passphrase)
	if err != nil {
		return err
	}
	next := map[string]string{}
	for _, acct := range src.Accounts() {
		if isVaultMachineLocalAccount(acct) {
			continue
		}
		s, ok, err := src.Get(acct)
		if err != nil {
			return fmt.Errorf("read the pulled vault: %w", err)
		}
		if ok {
			next[acct] = s
		}
	}

	// Under the lock throughout: a secret saved meanwhile must not fall
	// between the old contents and the new.
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return errors.New("vault is locked; unlock it first")
	}
	before := v.file.Accounts()
	if err := v.file.replaceAll(next, isVaultMachineLocalAccount, passphrase); err != nil {
		return err
	}
	for _, acct := range before {
		if b, ok := v.memory[acct]; ok {
			wipeBytes(b)
			delete(v.memory, acct)
		}
	}
	if SidecarExists(v.path) {
		// Left as it was it would hold a passphrase that opens nothing.
		if err := WriteSidecar(v.path, passphrase); err != nil {
			_ = DeleteSidecar(v.path)
		}
	}
	_ = DropOwnAccounts(v.path) // of an earlier swap: what is here is newer
	return nil
}

// replaceAll writes the vault anew under passphrase: entries, plus the present
// ones keep says yes to.
func (v *UnlockedVault) replaceAll(entries map[string]string, keep func(string) bool, passphrase string) error {
	if passphrase == "" {
		return errors.New("vault: empty passphrase")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	kdf, err := freshKDFParams()
	if err != nil {
		return err
	}
	key, err := deriveKey([]byte(passphrase), kdf)
	if err != nil {
		return err
	}
	out := make(map[string]vaultItem, len(entries)+1)
	put := func(acct string, pt []byte) error {
		it, err := encrypt(key, pt)
		if err != nil {
			return fmt.Errorf("vault: encrypt %s: %w", acct, err)
		}
		out[acct] = it
		return nil
	}
	if err := put(sentinelKey, sentinelPlaintext); err != nil {
		return err
	}
	for acct, s := range entries {
		if err := put(acct, []byte(s)); err != nil {
			return err
		}
	}
	for acct, it := range v.file.Entries {
		if acct == sentinelKey || !keep(acct) {
			continue
		}
		pt, err := decrypt(v.key, it)
		if err != nil {
			return fmt.Errorf("vault: re-decrypt %s: %w", acct, err)
		}
		if err := put(acct, pt); err != nil {
			return err
		}
	}
	prevKDF, prevEntries, prevKey := v.file.KDF, v.file.Entries, v.key
	v.file.KDF, v.file.Entries, v.key = kdf, out, key
	if err := v.flush(); err != nil {
		v.file.KDF, v.file.Entries, v.key = prevKDF, prevEntries, prevKey
		return err
	}
	return nil
}

// The other way in is a restart that swaps the vault file (backup.
// StageVaultOnly). Nothing can write into the new file before its passphrase
// is typed, so this machine's accounts wait next to it, sealed for the
// machine, and go in at the first unlock.
func ownPath(vaultPath string) string { return vaultPath + ".own" }

// SealOwnAccounts returns this machine's accounts sealed for InstallOwnAccounts;
// nil on a platform whose machine seal does not encrypt (android): there they
// are kept only by AdoptSnapshotVault.
func (v *Vault) SealOwnAccounts() ([]byte, error) {
	if !machineSealEncrypts {
		return nil, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return nil, errors.New("vault is locked; unlock it first")
	}
	own := map[string]string{}
	for _, acct := range v.file.Accounts() {
		if !isVaultMachineLocalAccount(acct) {
			continue
		}
		s, ok, err := v.file.Get(acct)
		if err != nil {
			return nil, err
		}
		if ok {
			own[acct] = s
		}
	}
	raw, err := json.Marshal(own)
	if err != nil {
		return nil, err
	}
	defer wipeBytes(raw)
	return SealForMachine(raw)
}

// OwnAccountsWaiting reports accounts that wait for the first unlock.
func OwnAccountsWaiting(vaultPath string) bool { return FileExists(ownPath(vaultPath)) }

// InstallOwnAccounts puts sealed accounts next to a vault file that was just
// swapped in.
func InstallOwnAccounts(vaultPath string, sealed []byte) error {
	return os.WriteFile(ownPath(vaultPath), sealed, 0o600)
}

// DropOwnAccounts forgets waiting accounts: a restored backup brings its own.
func DropOwnAccounts(vaultPath string) error {
	if err := os.Remove(ownPath(vaultPath)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// takeOwnMu: a second caller finds the file gone instead of importing it over
// what the first one saved after its import.
var takeOwnMu sync.Mutex

// takeOwn moves waiting accounts into the vault just unlocked and drops the
// ones the swapped file brought from another machine, in one write. The file
// goes once that is saved; one that cannot be read goes too, as it never will
// be.
func takeOwn(path string, uv *UnlockedVault) error {
	takeOwnMu.Lock()
	defer takeOwnMu.Unlock()
	sealed, err := os.ReadFile(ownPath(path))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	own := map[string]string{}
	raw, err := OpenForMachine(sealed)
	if err == nil {
		defer wipeBytes(raw)
		err = json.Unmarshal(raw, &own)
	}
	if err != nil {
		// The other machine's still go: a catalog token used twice ends the
		// session there.
		log.Printf("vault: this machine's waiting secrets cannot be read, dropped: %v", err)
		own = nil
	}
	if err := uv.replaceOwn(own); err != nil {
		return err
	}
	return DropOwnAccounts(path)
}

// replaceOwn swaps every machine-local entry for the given ones.
func (v *UnlockedVault) replaceOwn(own map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	next := make(map[string]vaultItem, len(v.file.Entries))
	for acct, it := range v.file.Entries {
		if !isVaultMachineLocalAccount(acct) {
			next[acct] = it
		}
	}
	for acct, s := range own {
		if !isVaultMachineLocalAccount(acct) {
			continue
		}
		it, err := encrypt(v.key, []byte(s))
		if err != nil {
			return fmt.Errorf("vault: encrypt %s: %w", acct, err)
		}
		next[acct] = it
	}
	prev := v.file.Entries
	v.file.Entries = next
	if err := v.flush(); err != nil {
		v.file.Entries = prev
		return err
	}
	return nil
}

// settleOwn runs before a machine-local account is written: accounts still
// waiting (their import failed at the unlock) go in first, or the next unlock
// would put the older ones over this write.
func (v *Vault) settleOwn(file *UnlockedVault, account string) error {
	if !isVaultMachineLocalAccount(account) || !OwnAccountsWaiting(v.path) {
		return nil
	}
	if err := takeOwn(v.path, file); err != nil {
		return fmt.Errorf("this machine's own secrets are not back in the vault yet: %w", err)
	}
	v.mu.Lock()
	for acct, b := range v.memory {
		if isVaultMachineLocalAccount(acct) {
			wipeBytes(b)
			delete(v.memory, acct)
		}
	}
	v.mu.Unlock()
	return nil
}

// OnOwnChange calls fn after a machine-local account was written or removed
// (a catalog sign-in rotates its token by itself), so a copy waiting for a
// restart is kept up to date.
func (v *Vault) OnOwnChange(fn func()) {
	v.mu.Lock()
	v.ownChanged = fn
	v.mu.Unlock()
}

func (v *Vault) tellOwnChange(account string) {
	if !isVaultMachineLocalAccount(account) {
		return
	}
	v.mu.Lock()
	fn := v.ownChanged
	v.mu.Unlock()
	if fn != nil {
		fn()
	}
}
