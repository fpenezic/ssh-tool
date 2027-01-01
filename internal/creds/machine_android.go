//go:build android

package creds

import (
	"errors"
	"os"
)

// StableMachineID on Android returns the device hostname. There is no
// /etc/machine-id here (see the note above), and the value is only used
// for tunnel presence, not for the sidecar key (which is disabled on
// Android). Distinctness across devices is what presence needs, and the
// hostname provides that; an empty string only if even that is absent,
// which the presence caller treats as "every record is foreign" (fail
// safe, never a false self-match).
func StableMachineID() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return ""
}

// Machine-bound auto-unlock is disabled on Android. There is no stable
// machine-id (and the Linux /etc/machine-id derivation in machine.go is
// absent on Android), so the sidecar would fall back to a weak
// hostname-derived key that defeats the lock. On Android the user types
// the passphrase each launch instead. A future build will back this with
// EncryptedSharedPreferences + BiometricPrompt (see plan P3).
//
// These stubs satisfy the same exported surface as machine.go (which is
// excluded on Android) so callers in vault.go / app.go / backup compile
// and become no-ops.

const sidecarSuffix = ".local.key"

// SidecarPath is kept for API parity; nothing is written here on Android.
func SidecarPath(vaultPath string) string { return vaultPath + sidecarSuffix }

// SidecarExists always reports false: auto-unlock is off on Android.
func SidecarExists(string) bool { return false }

// SidecarStrengthKind / SidecarStrength are kept for API parity with the
// desktop machine.go so vault.go compiles. Auto-unlock is disabled on Android
// (the user types the passphrase each launch), so there is never a sidecar to
// classify - always "none".
type SidecarStrengthKind string

const (
	SidecarStrengthNone   SidecarStrengthKind = "none"
	SidecarStrengthWeak   SidecarStrengthKind = "weak"
	SidecarStrengthStrong SidecarStrengthKind = "strong"
)

// SidecarStrength always reports none: no auto-unlock sidecar on Android.
func SidecarStrength(string) SidecarStrengthKind { return SidecarStrengthNone }

// WriteSidecar is a no-op on Android.
func WriteSidecar(string, string) error { return nil }

// ReadSidecar reports "no sidecar" so AutoUnlock cleanly falls through to
// the passphrase prompt.
func ReadSidecar(string) (string, error) { return "", nil }

// DeleteSidecar is a no-op on Android.
func DeleteSidecar(string) error { return nil }

// SealForMachine / OpenForMachine back the desktop backup restore-pending
// flow, which is not used on Android. Provide identity-ish stubs so the
// backup package still compiles; the data never round-trips through a
// real Android backup path in this build.
// machineSealEncrypts: see SealOwnAccounts.
const machineSealEncrypts = false

func SealForMachine(plaintext []byte) ([]byte, error) { return plaintext, nil }

func OpenForMachine(blob []byte) ([]byte, error) { return blob, nil }

// SealForThisUser / OpenForThisUser: nothing seals this way on android (the
// VPN plugins that need it do not run there).
func SealForThisUser(raw []byte) ([]byte, error)    { return sealOwn(raw) }
func OpenForThisUser(sealed []byte) ([]byte, error) { return openOwn(sealed) }

// No waiting copy on android (machineSealEncrypts).
func sealOwn([]byte) ([]byte, error) { return nil, errors.New("not on android") }
func openOwn([]byte) ([]byte, error) { return nil, errors.New("not on android") }
