package creds

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	_ = os.Remove(ownPath(v.path)) // of an earlier swap: what is here is newer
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

// takeOwn moves waiting accounts into the vault just unlocked and drops the
// ones the swapped file brought from another machine. The file goes only once
// all of it is saved. Best effort: the vault is open either way.
func takeOwn(path string, uv *UnlockedVault) error {
	sealed, err := os.ReadFile(ownPath(path))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	raw, err := OpenForMachine(sealed)
	if err != nil {
		return err
	}
	defer wipeBytes(raw)
	own := map[string]string{}
	if err := json.Unmarshal(raw, &own); err != nil {
		return err
	}
	for _, acct := range uv.Accounts() {
		if _, mine := own[acct]; !mine && isVaultMachineLocalAccount(acct) {
			if err := uv.Delete(acct); err != nil {
				return err
			}
		}
	}
	for acct, s := range own {
		if !isVaultMachineLocalAccount(acct) {
			continue
		}
		if err := uv.Put(acct, s); err != nil {
			return err
		}
	}
	return os.Remove(ownPath(path))
}
