package bitwarden

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Field names a resolvable value inside a cipher.
const (
	FieldPassword   = "password"
	FieldUsername   = "username"
	FieldTotp       = "\x00totp"   // for the one-time code; not a value a credential can name
	FieldPrivateKey = "privatekey" // SSH-key item private key
)

var (
	// ErrCipherNotFound means the referenced item is not in the synced vault.
	ErrCipherNotFound = errors.New("bitwarden: cipher not found")
	// ErrFieldEmpty means the referenced field exists but has no value.
	ErrFieldEmpty = errors.New("bitwarden: field is empty")
	// errForgotten: the keys are gone (a lock, or a newer copy took over).
	errForgotten = errors.New("bitwarden: the vault was closed meanwhile")
	// ErrWrongMaster means the master password failed to decrypt the user key.
	ErrWrongMaster = errors.New("bitwarden: wrong master password")
)

// Vault is a decrypted-in-memory view of one server's sync payload. It holds the
// user key and every unwrapped org key, plus the raw ciphers/collections/orgs so
// Resolve and Browse work without re-decrypting keys per call. Never persisted.
type Vault struct {
	// mu: Forget wipes the keys under it, so not while Resolve or Browse
	// reads them.
	mu     sync.RWMutex
	closed bool

	userKey     symKey
	orgKeys     map[string]symKey // orgID -> key
	ciphers     []cipherItem
	collections []collection
	orgs        []organization
	kdf         int
}

// OpenVault derives keys from the master password and the sync payload, then
// returns a decrypted Vault. rawSync is the JSON body of /api/sync.
func OpenVault(rawSync []byte, master string) (*Vault, error) {
	var sr syncResp
	if err := json.Unmarshal(rawSync, &sr); err != nil {
		return nil, fmt.Errorf("bitwarden: decode sync: %w", err)
	}
	return openVaultFrom(&sr, master)
}

func openVaultFrom(sr *syncResp, master string) (*Vault, error) {
	salt := sr.Profile.Email
	if u := sr.UserDecryption.KeySalt; u != nil && u.Salt != "" {
		salt = u.Salt
	}
	mk, err := deriveMasterKey(master, salt, sr.Profile)
	if err != nil {
		return nil, err
	}
	stretched := stretchMasterKey(mk)
	rawKey, err := decryptSym(sr.Profile.Key, stretched)
	if err != nil {
		// A HMAC/padding failure here almost always means a wrong master pass.
		return nil, ErrWrongMaster
	}
	userKey, err := bytesToSymKey(rawKey)
	if err != nil {
		return nil, fmt.Errorf("bitwarden: read account key: %w", err)
	}

	v := &Vault{
		userKey:     userKey,
		orgKeys:     map[string]symKey{},
		ciphers:     sr.Ciphers,
		collections: sr.Collections,
		orgs:        sr.Profile.Organizations,
		kdf:         sr.Profile.Kdf,
	}

	if len(sr.Profile.Organizations) > 0 && sr.Profile.PrivateKey != "" {
		priv, err := decryptRSAPrivateKey(sr.Profile.PrivateKey, userKey)
		if err != nil {
			return nil, fmt.Errorf("bitwarden: decrypt account private key: %w", err)
		}
		for _, org := range sr.Profile.Organizations {
			ok, err := unwrapOrgKey(org.Key, priv)
			if err != nil {
				// Skip an org we can't unwrap rather than failing the whole open;
				// its ciphers will report a missing key at resolve/browse time.
				continue
			}
			v.orgKeys[org.ID] = ok
		}
	}
	return v, nil
}

// Forget zeroes all key material.
func (v *Vault) Forget() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
	v.userKey.zero()
	for id, k := range v.orgKeys {
		k.zero()
		delete(v.orgKeys, id)
	}
}

// keyFor returns the symmetric key that decrypts a cipher's fields. The base
// key is the org key when the cipher belongs to an organization, else the user
// key. A cipher saved by a newer Bitwarden client carries its own item key
// (cipher key encryption), wrapped by that base key; its fields are then
// encrypted with the item key, not the base key.
func (v *Vault) keyFor(c *cipherItem) (symKey, error) {
	base := v.userKey
	if c.OrganizationID != "" {
		k, ok := v.orgKeys[c.OrganizationID]
		if !ok {
			return symKey{}, fmt.Errorf("bitwarden: no key for organization %s", c.OrganizationID)
		}
		base = k
	}
	if c.Key == "" {
		return base, nil
	}
	k, err := decryptToSymKey(c.Key, base)
	if err != nil {
		return symKey{}, fmt.Errorf("bitwarden: item key of %s: %w", c.ID, err)
	}
	return k, nil
}

// decStr decrypts an EncString with a given key, tolerating an empty input.
func decStr(s string, key symKey) (string, error) {
	if s == "" {
		return "", nil
	}
	b, err := decryptSym(s, key)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (v *Vault) findCipher(id string) *cipherItem {
	for i := range v.ciphers {
		if v.ciphers[i].ID == id {
			return &v.ciphers[i]
		}
	}
	return nil
}

// customPrefix marks a custom field in a reference whose name would be read
// as one of the item's own fields.
const customPrefix = "custom:"

// needsPrefix: the custom field's name alone would mean something else.
func needsPrefix(name string) bool {
	n := normalizeField(name)
	return n == FieldPassword || n == FieldUsername || n == FieldPrivateKey || n == "totp" || strings.HasPrefix(n, customPrefix)
}

// customRef is what a picker saves for the custom field called name.
func customRef(name string) string {
	if needsPrefix(name) {
		return customPrefix + name
	}
	return name
}

// customField is the encrypted value of the custom field called name; one
// spelled exactly so goes before one that differs in case. "" for none.
func (it *openItem) customField(name string) string {
	enc := ""
	for _, f := range it.Fields {
		n, err := it.text(f.Name)
		switch {
		case err != nil:
		case n == name:
			return f.Value
		case enc == "" && equalFold(n, name):
			enc = f.Value
		}
	}
	return enc
}

// ownField is the encrypted value of one of the item's own fields.
func (it *openItem) ownField(field string) string {
	switch {
	case field == FieldPassword && it.Login != nil:
		return it.Login.Password
	case field == FieldUsername && it.Login != nil:
		return it.Login.Username
	case field == FieldTotp && it.Login != nil:
		return it.Login.Totp
	case field == FieldPrivateKey && it.SSHKey != nil:
		return it.SSHKey.PrivateKey
	}
	return ""
}

// Resolve decrypts the requested field of a cipher. field is one of the Field
// constants or what the picker saves for a custom field (customRef). Before
// there was a prefix a custom "Password" was saved as such, while the item's
// own fields were always saved in lower case: any other spelling is a custom
// field first. The TOTP secret is given out for FieldTotp alone.
func (v *Vault) Resolve(cipherID, field string) (string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return "", errForgotten
	}
	c := v.findCipher(cipherID)
	if c == nil {
		return "", ErrCipherNotFound
	}
	it, err := v.open(c)
	if err != nil {
		return "", err
	}
	defer it.close()
	if field == "" {
		field = FieldPassword
	}

	var enc string
	switch field {
	case FieldPassword, FieldUsername, FieldPrivateKey, FieldTotp:
		enc = it.ownField(field)
	default:
		// "custom:x" itself was saved before there was a prefix.
		if name, ok := strings.CutPrefix(field, customPrefix); ok && needsPrefix(name) {
			enc = it.customField(name)
			break
		}
		if enc = it.customField(field); enc == "" {
			enc = it.ownField(normalizeField(field))
		}
	}
	if enc == "" {
		return "", ErrFieldEmpty
	}
	out, err := it.text(enc)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "", ErrFieldEmpty
	}
	return out, nil
}
