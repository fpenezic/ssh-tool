package creds

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"ssh-tool/internal/store"
)

// randomHex returns 2*n hex characters of crypto/rand entropy. Used
// to mint unique vault account names for history snapshots.
func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// rand.Read on a healthy OS is infallible; if it fails we'd
		// rather crash loudly than silently produce predictable
		// vault account names.
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return hex.EncodeToString(buf)
}

// Service combines the DB credential repo with the Vault facade. The IPC
// layer in app.go calls into here so commands don't have to thread the two
// together.
type Service struct {
	DB    *store.DB
	Vault *Vault
	// Replaced, if set, is told as soon as a credential's password or key is
	// another one in the vault, whatever becomes of the rest of the rotation.
	Replaced func(id string)

	// One key rotation at a time: a failed one puts the previous key back,
	// which must not be a key another rotation has replaced meanwhile.
	rotateKeyMu sync.Mutex
}

// CreateInput is a tagged union; the same shape we used in Rust IPC.
type CreateInput struct {
	Kind                 string   `json:"kind"`
	Name                 string   `json:"name"`
	FolderID             *string  `json:"folder_id"`
	Hint                 *string  `json:"hint"`
	Tags                 []string `json:"tags"`
	DefaultUsername      *string  `json:"default_username"`
	RotationReminderDays *int64   `json:"rotation_reminder_days"`
	// ExpiresAt is the token/key expiry as a unix timestamp (nil = no
	// expiry). Set by the user for time-limited secrets - API tokens,
	// setup / auth keys - so the UI can warn before they lapse.
	ExpiresAt *int64 `json:"expires_at"`

	// password
	Password string `json:"password"`

	// key_generate
	Params *GenerateParams `json:"params"`

	// key_import_paste
	PrivateOpenSSH string  `json:"private_openssh"`
	Passphrase     *string `json:"passphrase"`

	// key_file_ref
	KeyPath string `json:"key_path"`

	// agent
	SocketPath  *string `json:"socket_path"`
	Fingerprint *string `json:"fingerprint"`

	// opkssh
	KeyBasename                      string  `json:"key_basename"`
	OpksshConfigYAML                 string  `json:"opkssh_config_yaml"`
	ProviderHint                     *string `json:"provider_hint"`
	MaxCertAgeHours                  *uint32 `json:"max_cert_age_hours"`
	MaxCertAgeSeconds                *uint32 `json:"max_cert_age_seconds"`
	MinRemainingBeforeRefreshMinutes *uint32 `json:"min_remaining_before_refresh_minutes"`

	// api_token
	APITokenID     string `json:"api_token_id"`
	APITokenSecret string `json:"api_token_secret"`

	// certificate - the imported file (.p12 / .pfx / .pem; base64 over
	// IPC) and the password that opens it. Only the converted bundle is
	// stored; see ParseClientCert.
	CertData     []byte `json:"cert_data"`
	CertKeyData  []byte `json:"cert_key_data"` // optional separate key file (PEM)
	CertPassword string `json:"cert_password"`

	// keepass - a reference into a registered .kdbx. No secret is passed or
	// stored; the secret is read from KeePass at connect time.
	KeepassDBID      string `json:"keepass_db_id"`
	KeepassEntryUUID string `json:"keepass_entry_uuid"`
	KeepassField     string `json:"keepass_field"` // "password" | custom field | attachment key
	// KeepassIsKey marks the referenced field as a private key (so the resolver
	// parses it as a signer) rather than a password.
	KeepassIsKey bool `json:"keepass_is_key"`

	// bitwarden - a reference into a registered Vaultwarden / Bitwarden server.
	// No secret is passed or stored; the secret is read from the server's vault
	// at connect time.
	BitwardenServerID string `json:"bitwarden_server_id"`
	BitwardenCipherID string `json:"bitwarden_cipher_id"`
	BitwardenField    string `json:"bitwarden_field"` // "password" | "username" | "privatekey" | custom field
	// BitwardenIsKey marks the referenced field as a private key.
	BitwardenIsKey bool `json:"bitwarden_is_key"`

	// infisical - a reference into a registered Infisical server. No secret is
	// passed or stored; the value is read from the server at connect time.
	InfisicalServerID    string `json:"infisical_server_id"`
	InfisicalProjectID   string `json:"infisical_project_id"`
	InfisicalEnvironment string `json:"infisical_environment"`
	InfisicalSecretPath  string `json:"infisical_secret_path"` // "" => "/"
	InfisicalKey         string `json:"infisical_key"`
	// InfisicalIsKey marks the referenced secret value as a private key.
	InfisicalIsKey bool `json:"infisical_is_key"`
}

// CreateResult mirrors the Rust struct; public_key + fingerprint surfaced to
// UI for key-generate / key-import flows.
type CreateResult struct {
	Credential  *store.CredentialRef `json:"credential"`
	PublicKey   *string              `json:"public_key"`
	Fingerprint *string              `json:"fingerprint"`
}

func hintStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *Service) Create(in CreateInput) (*CreateResult, error) {
	switch in.Kind {
	case "password":
		return s.createPassword(in)
	case "key_generate":
		return s.createKeyGenerate(in)
	case "key_import_paste":
		return s.createKeyImportPaste(in)
	case "key_file_ref":
		return s.createKeyFileRef(in)
	case "agent":
		return s.createAgent(in)
	case "opkssh":
		return s.createOpkssh(in)
	case "api_token":
		return s.createAPIToken(in)
	case "certificate":
		return s.createCertificate(in)
	case "keepass":
		return s.createKeepass(in)
	case "bitwarden":
		return s.createBitwarden(in)
	case "infisical":
		return s.createInfisical(in)
	default:
		return nil, fmt.Errorf("unknown credential kind: %s", in.Kind)
	}
}

// createKeepass stores a credential that resolves its secret from a KeePass
// entry at connect time. Nothing is written to the vault - only the reference
// (db id + entry UUID + field) lives in the credential config. The credential
// kind is CredKey when the field is a private key, else CredPassword, so the
// SSH layer builds the right auth method. StorageMode is External: the secret
// lives outside our stores entirely.
func (s *Service) createKeepass(in CreateInput) (*CreateResult, error) {
	if in.KeepassDBID == "" || in.KeepassEntryUUID == "" {
		return nil, fmt.Errorf("validation: keepass reference is incomplete")
	}
	field := in.KeepassField
	if field == "" {
		field = "password"
	}
	kind := store.CredPassword
	if in.KeepassIsKey {
		kind = store.CredKey
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:    in.FolderID,
		Name:        in.Name,
		Kind:        kind,
		StorageMode: store.StorageExternal,
		Hint:        hintStr(in.Hint),
		Tags:        in.Tags,
		Config: map[string]any{
			"keepass_ref": map[string]any{
				"db_id":      in.KeepassDBID,
				"entry_uuid": in.KeepassEntryUUID,
				"field":      field,
			},
		},
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "created (keepass reference)", "user", false)
	return &CreateResult{Credential: cred}, nil
}

// createBitwarden stores a credential that resolves its secret from a
// Vaultwarden / Bitwarden item at connect time. Nothing is written to the local
// vault - only the reference (server id + cipher id + field) lives in the
// credential config. The kind is CredKey when the field is a private key, else
// CredPassword. StorageMode is External. Mirrors createKeepass.
func (s *Service) createBitwarden(in CreateInput) (*CreateResult, error) {
	if in.BitwardenServerID == "" || in.BitwardenCipherID == "" {
		return nil, fmt.Errorf("validation: bitwarden reference is incomplete")
	}
	field := in.BitwardenField
	if field == "" {
		field = "password"
	}
	kind := store.CredPassword
	if in.BitwardenIsKey {
		kind = store.CredKey
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:    in.FolderID,
		Name:        in.Name,
		Kind:        kind,
		StorageMode: store.StorageExternal,
		Hint:        hintStr(in.Hint),
		Tags:        in.Tags,
		Config: map[string]any{
			"bitwarden_ref": map[string]any{
				"server_id": in.BitwardenServerID,
				"cipher_id": in.BitwardenCipherID,
				"field":     field,
			},
		},
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "created (bitwarden reference)", "user", false)
	return &CreateResult{Credential: cred}, nil
}

// createInfisical stores a credential that resolves its secret from an Infisical
// secret at connect time. Nothing is written to the local vault - only the
// reference (server + project + environment + path + key) lives in the
// credential config. Kind is CredKey when the value is a private key, else
// CredPassword. StorageMode is External. Mirrors createBitwarden.
func (s *Service) createInfisical(in CreateInput) (*CreateResult, error) {
	if in.InfisicalServerID == "" || in.InfisicalProjectID == "" || in.InfisicalEnvironment == "" || in.InfisicalKey == "" {
		return nil, fmt.Errorf("validation: infisical reference is incomplete")
	}
	path := in.InfisicalSecretPath
	if path == "" {
		path = "/"
	}
	kind := store.CredPassword
	if in.InfisicalIsKey {
		kind = store.CredKey
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:    in.FolderID,
		Name:        in.Name,
		Kind:        kind,
		StorageMode: store.StorageExternal,
		Hint:        hintStr(in.Hint),
		Tags:        in.Tags,
		Config: map[string]any{
			"infisical_ref": map[string]any{
				"server_id":   in.InfisicalServerID,
				"project_id":  in.InfisicalProjectID,
				"environment": in.InfisicalEnvironment,
				"secret_path": path,
				"key":         in.InfisicalKey,
			},
		},
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "created (infisical reference)", "user", false)
	return &CreateResult{Credential: cred}, nil
}

// createAPIToken stores an opaque token: identifier (e.g.
// "user@realm!tokenid" for proxmox) in the credential's config map,
// secret in the vault. Used by the dynamic-inventory layer; not SSH
// auth material.
func (s *Service) createAPIToken(in CreateInput) (*CreateResult, error) {
	if in.APITokenSecret == "" {
		return nil, fmt.Errorf("validation: api_token_secret is empty")
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:             in.FolderID,
		Name:                 in.Name,
		Kind:                 store.CredAPIToken,
		StorageMode:          store.StorageManaged,
		Hint:                 hintStr(in.Hint),
		Tags:                 in.Tags,
		Config:               map[string]any{"token_id": in.APITokenID},
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	vk := VaultAccountKey(cred.ID)
	if err := s.Vault.Put(vk, in.APITokenSecret); err != nil {
		_ = s.DB.DeleteCredential(cred.ID)
		return nil, err
	}
	if err := s.DB.SetCredentialVaultKey(cred.ID, vk); err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "created", "user", false)
	cred, err = s.DB.GetCredential(cred.ID)
	if err != nil {
		return nil, err
	}
	return &CreateResult{Credential: cred}, nil
}

// Row-then-vault atomic creation: insert metadata, write secret, patch
// vault_key. If vault write fails the row is deleted.
func (s *Service) createPassword(in CreateInput) (*CreateResult, error) {
	if in.Password == "" {
		return nil, fmt.Errorf("validation: password is empty")
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:             in.FolderID,
		Name:                 in.Name,
		Kind:                 store.CredPassword,
		StorageMode:          store.StorageManaged,
		Hint:                 hintStr(in.Hint),
		Tags:                 in.Tags,
		Config:               map[string]any{},
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	vk := VaultAccountKey(cred.ID)
	if err := s.Vault.Put(vk, in.Password); err != nil {
		_ = s.DB.DeleteCredential(cred.ID)
		return nil, err
	}
	if err := s.DB.SetCredentialVaultKey(cred.ID, vk); err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "created", "user", false)
	cred, err = s.DB.GetCredential(cred.ID)
	if err != nil {
		return nil, err
	}
	return &CreateResult{Credential: cred}, nil
}

func (s *Service) createKeyGenerate(in CreateInput) (*CreateResult, error) {
	if in.Params == nil {
		return nil, fmt.Errorf("validation: missing params")
	}
	gen, err := Generate(*in.Params)
	if err != nil {
		return nil, err
	}
	stored, err := DecryptPrivate(gen.PrivateOpenSSH, in.Params.Passphrase)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{
		"key_type":           string(in.Params.KeyType),
		"comment":            in.Params.Comment,
		"algorithm":          gen.Algorithm,
		"fingerprint_sha256": gen.FingerprintSha256,
		"has_passphrase":     in.Params.Passphrase != nil && *in.Params.Passphrase != "",
	}
	if in.Params.Bits != nil {
		cfg["key_bits"] = *in.Params.Bits
	}
	pubCopy := gen.PublicOpenSSH
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:             in.FolderID,
		Name:                 in.Name,
		Kind:                 store.CredKey,
		StorageMode:          store.StorageManaged,
		Hint:                 hintStr(in.Hint),
		Tags:                 in.Tags,
		Config:               cfg,
		PublicKey:            &pubCopy,
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	vk := VaultAccountKey(cred.ID)
	if err := s.Vault.Put(vk, stored); err != nil {
		_ = s.DB.DeleteCredential(cred.ID)
		return nil, err
	}
	if err := s.DB.SetCredentialVaultKey(cred.ID, vk); err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "generated", "user", false)
	cred, err = s.DB.GetCredential(cred.ID)
	if err != nil {
		return nil, err
	}
	fp := gen.FingerprintSha256
	return &CreateResult{Credential: cred, PublicKey: &pubCopy, Fingerprint: &fp}, nil
}

func (s *Service) createKeyImportPaste(in CreateInput) (*CreateResult, error) {
	if in.PrivateOpenSSH == "" {
		return nil, fmt.Errorf("validation: empty key text")
	}
	// A pasted PuTTY .ppk is converted to OpenSSH up front; the passphrase (if
	// any) is consumed by the conversion and the stored key is unencrypted, so
	// the rest of this function treats it exactly like a pasted OpenSSH key.
	keyText := in.PrivateOpenSSH
	passphrase := in.Passphrase
	if IsPPK([]byte(keyText)) {
		pw := ""
		if passphrase != nil {
			pw = *passphrase
		}
		converted, err := ConvertPPKToOpenSSH([]byte(keyText), pw)
		if err != nil {
			return nil, err
		}
		keyText = converted
		passphrase = nil // the converted key is unencrypted
	}
	in.PrivateOpenSSH = keyText
	in.Passphrase = passphrase
	parsed, err := ParsePrivate(in.PrivateOpenSSH, in.Passphrase)
	if err != nil {
		return nil, err
	}
	stored, err := DecryptPrivate(in.PrivateOpenSSH, in.Passphrase)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{
		"algorithm":          parsed.Algorithm,
		"fingerprint_sha256": parsed.FingerprintSha256,
		"has_passphrase":     in.Passphrase != nil && *in.Passphrase != "",
	}
	pubCopy := parsed.PublicOpenSSH
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:             in.FolderID,
		Name:                 in.Name,
		Kind:                 store.CredKey,
		StorageMode:          store.StorageManaged,
		Hint:                 hintStr(in.Hint),
		Tags:                 in.Tags,
		Config:               cfg,
		PublicKey:            &pubCopy,
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	vk := VaultAccountKey(cred.ID)
	if err := s.Vault.Put(vk, stored); err != nil {
		_ = s.DB.DeleteCredential(cred.ID)
		return nil, err
	}
	if err := s.DB.SetCredentialVaultKey(cred.ID, vk); err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(cred.ID, "imported", "import", false)
	cred, err = s.DB.GetCredential(cred.ID)
	if err != nil {
		return nil, err
	}
	fp := parsed.FingerprintSha256
	return &CreateResult{Credential: cred, PublicKey: &pubCopy, Fingerprint: &fp}, nil
}

func (s *Service) createKeyFileRef(in CreateInput) (*CreateResult, error) {
	path := expandHome(in.KeyPath)

	// A .ppk on disk can't be a live file reference: the connect-time resolver
	// (resolveKey, StorageFileRef) only parses OpenSSH. So if the picked file is
	// a .ppk, read + convert it and import it as a MANAGED key (OpenSSH in the
	// vault) instead of linking to the file. A non-ppk file keeps the existing
	// file-ref behaviour.
	if raw, err := os.ReadFile(path); err == nil && IsPPK(raw) {
		pw := ""
		if in.Passphrase != nil {
			pw = *in.Passphrase
		}
		converted, cErr := ConvertPPKToOpenSSH(raw, pw)
		if cErr != nil {
			return nil, cErr
		}
		pasteIn := in
		pasteIn.PrivateOpenSSH = converted
		pasteIn.Passphrase = nil // converted key is unencrypted
		return s.createKeyImportPaste(pasteIn)
	}

	cfg := map[string]any{
		"key_path":       path,
		"has_passphrase": in.Passphrase != nil && *in.Passphrase != "",
	}
	var pubKey *string
	if pubBytes, err := os.ReadFile(path + ".pub"); err == nil {
		s := strings.TrimSpace(string(pubBytes))
		if s != "" {
			pubKey = &s
		}
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:             in.FolderID,
		Name:                 in.Name,
		Kind:                 store.CredKey,
		StorageMode:          store.StorageFileRef,
		Hint:                 hintStr(in.Hint),
		Tags:                 in.Tags,
		Config:               cfg,
		PublicKey:            pubKey,
		DefaultUsername:      in.DefaultUsername,
		RotationReminderDays: in.RotationReminderDays,
		ExpiresAt:            in.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	if in.Passphrase != nil && *in.Passphrase != "" {
		pk := PassphraseAccountKey(cred.ID)
		if err := s.Vault.Put(pk, *in.Passphrase); err != nil {
			_ = s.DB.DeleteCredential(cred.ID)
			return nil, err
		}
		if err := s.DB.SetCredentialVaultKey(cred.ID, pk); err != nil {
			return nil, err
		}
	}
	_, _ = s.DB.AppendHistory(cred.ID, "linked to file", "import", false)
	cred, err = s.DB.GetCredential(cred.ID)
	if err != nil {
		return nil, err
	}
	return &CreateResult{Credential: cred, PublicKey: pubKey}, nil
}

func (s *Service) createAgent(in CreateInput) (*CreateResult, error) {
	cfg := map[string]any{}
	if in.SocketPath != nil {
		cfg["socket_path"] = *in.SocketPath
	}
	if in.Fingerprint != nil {
		cfg["key_fingerprint"] = *in.Fingerprint
	}
	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:        in.FolderID,
		Name:            in.Name,
		Kind:            store.CredAgent,
		StorageMode:     store.StorageExternal,
		Hint:            hintStr(in.Hint),
		Tags:            in.Tags,
		Config:          cfg,
		DefaultUsername: in.DefaultUsername,
	})
	if err != nil {
		return nil, err
	}
	return &CreateResult{Credential: cred}, nil
}

func (s *Service) createOpkssh(in CreateInput) (*CreateResult, error) {
	basename := in.KeyBasename
	if basename == "" {
		basename = "id_ecdsa"
	}
	cfg := map[string]any{
		"key_basename": basename,
	}
	if in.OpksshConfigYAML != "" {
		cfg["opkssh_config_yaml"] = in.OpksshConfigYAML
	}
	if in.ProviderHint != nil {
		cfg["provider_hint"] = *in.ProviderHint
	}
	// Stored in seconds so a short age is expressible; the hours key is kept
	// in sync for anything still reading the old shape.
	maxAgeSecs := uint32(168 * 3600)
	switch {
	case in.MaxCertAgeSeconds != nil && *in.MaxCertAgeSeconds > 0:
		maxAgeSecs = *in.MaxCertAgeSeconds
	case in.MaxCertAgeHours != nil && *in.MaxCertAgeHours > 0:
		maxAgeSecs = *in.MaxCertAgeHours * 3600
	}
	cfg["max_cert_age_seconds"] = maxAgeSecs
	cfg["max_cert_age_hours"] = max(uint32(1), maxAgeSecs/3600)
	refresh := uint32(60)
	if in.MinRemainingBeforeRefreshMinutes != nil {
		refresh = *in.MinRemainingBeforeRefreshMinutes
	}
	cfg["min_remaining_before_refresh_minutes"] = refresh

	cred, err := s.DB.CreateCredential(store.NewCredential{
		FolderID:        in.FolderID,
		Name:            in.Name,
		Kind:            store.CredOpkssh,
		StorageMode:     store.StorageExternal,
		Hint:            hintStr(in.Hint),
		Tags:            in.Tags,
		Config:          cfg,
		DefaultUsername: in.DefaultUsername,
	})
	if err != nil {
		return nil, err
	}
	return &CreateResult{Credential: cred}, nil
}

// Delete refuses to remove a credential still referenced anywhere.
func (s *Service) Delete(id string) error {
	cred, err := s.DB.GetCredential(id)
	if err != nil {
		return err
	}
	uses, err := s.DB.CredentialUsage(id)
	if err != nil {
		return err
	}
	uses = slices.DeleteFunc(uses, func(u store.UsageRef) bool { return u.Unlisted })
	if len(uses) > 0 {
		return fmt.Errorf("in use by %d entities; reassign or remove them first", len(uses))
	}
	// Purge sealed secret history vault entries. The DB rows
	// disappear via ON DELETE CASCADE; the vault entries are
	// disjoint storage and we delete them explicitly so we don't
	// leak old plaintext under credhist:* accounts.
	hist, err := s.DB.ListSecretHistory(id)
	if err != nil {
		return err
	}
	for _, h := range hist {
		if err := s.Vault.DeleteStored(h.VaultAccount); err != nil {
			return err
		}
	}
	// The current secret last: until then the credential still works, should
	// one of the removals fail.
	// Wipe vault material if managed; file_ref untouched (just metadata).
	if cred.StorageMode == store.StorageManaged ||
		(cred.StorageMode == store.StorageFileRef && cred.VaultKey != nil) {
		if cred.VaultKey != nil {
			if err := s.Vault.DeleteStored(*cred.VaultKey); err != nil {
				return err
			}
		}
	}
	return s.DB.DeleteCredential(id)
}

// RevealSecret returns the raw vault secret for a credential.
// For password: the password string.
// For managed key: the private key PEM.
// For file_ref: the passphrase (if stored in vault).
func (s *Service) RevealSecret(id string) (string, error) {
	cred, err := s.DB.GetCredential(id)
	if err != nil {
		return "", err
	}
	if cred.VaultKey == nil {
		return "", fmt.Errorf("no vault secret for this credential")
	}
	secret, ok, err := s.Vault.Get(*cred.VaultKey)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("secret not found in vault (vault may be locked)")
	}
	return secret, nil
}

// RotateKey replaces the SSH key material for a managed key credential.
// generateNew=true: fresh keypair (preserves key type from config).
// generateNew=false: import provided privateOpenSSH PEM.
func (s *Service) RotateKey(id string, generateNew bool, privateOpenSSH string, passphrase *string) (*store.CredentialRef, error) {
	s.rotateKeyMu.Lock()
	defer s.rotateKeyMu.Unlock()
	cred, err := s.DB.GetCredential(id)
	if err != nil {
		return nil, err
	}
	if cred.Kind != store.CredKey {
		return nil, fmt.Errorf("rotate_key only works on key credentials")
	}
	if cred.StorageMode != store.StorageManaged {
		return nil, fmt.Errorf("rotate_key requires storage_mode=managed")
	}

	var newPrivate, newPublic, newAlgorithm, newFingerprint string
	if generateNew {
		kt := KeyEd25519
		if ktype, ok := cred.Config["key_type"].(string); ok {
			kt = KeyType(ktype)
		}
		gen, err := Generate(GenerateParams{KeyType: kt})
		if err != nil {
			return nil, err
		}
		newPrivate = gen.PrivateOpenSSH
		newPublic = gen.PublicOpenSSH
		newAlgorithm = gen.Algorithm
		newFingerprint = gen.FingerprintSha256
	} else {
		if privateOpenSSH == "" {
			return nil, fmt.Errorf("validation: no key provided")
		}
		parsed, err := ParsePrivate(privateOpenSSH, passphrase)
		if err != nil {
			return nil, err
		}
		if newPrivate, err = DecryptPrivate(privateOpenSSH, passphrase); err != nil {
			return nil, err
		}
		newPublic = parsed.PublicOpenSSH
		newAlgorithm = parsed.Algorithm
		newFingerprint = parsed.FingerprintSha256
	}

	vk := VaultAccountKey(cred.ID)
	if cred.VaultKey != nil {
		vk = *cred.VaultKey
	}
	// The vault and the row are two writes. If the row does not follow, the
	// old key goes back, or connects would sign with a key whose public half
	// is not the one shown and copied to hosts.
	// An old entry that cannot be read does not stop the rotation: replacing
	// it is how such a credential is repaired.
	prev, hadPrev, err := s.Vault.Get(vk)
	if err != nil {
		hadPrev = false
	}
	note := "key rotated (generated)"
	if !generateNew {
		note = "key rotated (imported)"
	}
	// A key replaced by mistake would be gone for good without this.
	forget := func() {}
	if hadPrev && prev != "" && prev != newPrivate {
		if forget, err = s.keepPreviousSecret(id, prev, note); err != nil {
			return nil, fmt.Errorf("the old key could not be kept, so it was not replaced: %w", err)
		}
	}
	if err := s.Vault.Put(vk, newPrivate); err != nil {
		forget()
		return nil, err
	}
	undo := func(err error) error {
		var uerr error
		if hadPrev && !errors.Is(err, store.ErrNotFound) { // deleted meanwhile: nothing to keep
			uerr = s.Vault.Put(vk, prev)
		} else {
			uerr = s.Vault.Delete(vk)
		}
		if uerr != nil {
			s.replaced(id)
			return fmt.Errorf("%w; the previous key could not be put back either: %v", err, uerr)
		}
		forget()
		return err
	}
	if cred.VaultKey == nil {
		if err := s.DB.SetCredentialVaultKey(id, vk); err != nil {
			return nil, undo(err)
		}
	}

	newCfg := make(map[string]any)
	for k, v := range cred.Config {
		newCfg[k] = v
	}
	newCfg["algorithm"] = newAlgorithm
	newCfg["fingerprint_sha256"] = newFingerprint
	newCfg["has_passphrase"] = passphrase != nil && *passphrase != ""

	if err := s.DB.WriteCredential(store.UpdateCredential{
		ID:        id,
		Config:    &newCfg,
		PublicKey: &newPublic,
	}); err != nil {
		return nil, undo(err)
	}
	// The new key is in use from here on, so nothing below fails the rotation.
	s.replaced(id)
	if err := s.DB.TouchCredentialRotated(id); err != nil {
		log.Printf("rotate key: rotation time: %v", err)
	}
	_, _ = s.DB.AppendHistory(id, note, "user", false)
	s.pruneSecretHistory(id)

	if now, err := s.DB.GetCredential(id); err == nil {
		return now, nil
	}
	cred.VaultKey, cred.Config, cred.PublicKey = &vk, newCfg, &newPublic
	return cred, nil
}

// secretHistoryRetention is how many previous secrets we keep
// sealed per credential. Older snapshots are dropped from both the
// DB and the vault on every successful rotation. Five matches the
// "Documents -> Files older than 5 versions are deleted" pattern most
// users already understand from cloud sync tools; adjust here when
// the configurable retention slider lands.
const secretHistoryRetention = 5

// snapshotPreviousSecret seals the current value of vaultAccount as
// a new history entry and prunes old entries past secretHistoryRetention.
// Best-effort: the snapshot failure is logged but does NOT block the
// rotation itself - a missing previous value (cred never set, vault
// locked) shouldn't deny the user their rotation. The retention prune
// is also best-effort for the same reason.
func (s *Service) snapshotPreviousSecret(credID, liveVaultAccount, note string) {
	prev, ok, err := s.Vault.Get(liveVaultAccount)
	if err != nil || !ok || prev == "" {
		// Nothing to snapshot (first-time set, locked vault, etc.).
		return
	}
	if _, err := s.keepPreviousSecret(credID, prev, note); err != nil {
		log.Printf("secret history: %v", err)
		return
	}
	s.pruneSecretHistory(credID)
}

// keepPreviousSecret stores prev as a history entry; forget takes it out again.
func (s *Service) keepPreviousSecret(credID, prev, note string) (forget func(), err error) {
	account := HistoryVaultAccountKey()
	drop := func() bool {
		err := s.Vault.DeleteStored(account)
		if err != nil {
			log.Printf("secret history: %v", err)
		}
		return err == nil
	}
	if err := s.Vault.Put(account, prev); err != nil {
		return nil, err
	}
	row, err := s.DB.AppendSecretHistory(credID, account, note, "user")
	if err != nil {
		drop() // no row names it, so nothing would remove it later
		return nil, err
	}
	return func() {
		if !drop() {
			return // the row stays: it alone names what is left in the vault
		}
		if _, err := s.DB.DeleteSecretHistory(row.ID); err != nil {
			log.Printf("secret history: %v", err)
		}
	}, nil
}

// pruneSecretHistory keeps the last secretHistoryRetention entries. Anything
// older is dropped from both DB and vault. If pruning fails, we leave the rows
// alone - a stale entry is a smaller bug than a partially-pruned state.
func (s *Service) pruneSecretHistory(credID string) {
	prune, err := s.DB.SecretHistoryAccountsToPrune(credID, secretHistoryRetention)
	if err != nil || len(prune) == 0 {
		return
	}
	// A row whose secret is still on disk stays, so the next rotation tries
	// it again.
	gone := prune[:0]
	for _, acct := range prune {
		if err := s.Vault.DeleteStored(acct); err != nil {
			log.Printf("secret history: prune: %v", err)
			continue
		}
		gone = append(gone, acct)
	}
	if len(gone) > 0 {
		if err := s.DB.DeleteSecretHistoryRowsByAccount(gone); err != nil {
			log.Printf("secret history: prune rows: %v", err)
		}
	}
}

// HistoryVaultAccountKey returns a vault account name for a new
// history snapshot. Random suffix so two rotations within the same
// second can't collide.
func HistoryVaultAccountKey() string {
	return "credhist:" + randomHex(16)
}

// ListSecretHistory returns the sealed history metadata for a
// credential. Plaintext is intentionally not included - UI fetches
// it lazily via RevealSecretHistory.
func (s *Service) ListSecretHistory(credID string) ([]store.CredentialSecretHistoryEntry, error) {
	return s.DB.ListSecretHistory(credID)
}

// RevealSecretHistory unseals one history snapshot. Same caveats as
// RevealSecret: caller drives clipboard auto-clear.
func (s *Service) RevealSecretHistory(historyID string) (string, error) {
	h, err := s.DB.GetSecretHistory(historyID)
	if err != nil {
		return "", err
	}
	v, ok, err := s.Vault.Get(h.VaultAccount)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("history entry has no sealed value (vault entry missing)")
	}
	return v, nil
}

// DeleteSecretHistoryEntry purges one snapshot from both DB + vault.
// Useful for explicit "forget this rotation" UX.
func (s *Service) DeleteSecretHistoryEntry(historyID string) error {
	// The secret first: once the row is gone nothing names the vault entry
	// any more, so one that did not go could not be removed again.
	h, err := s.DB.GetSecretHistory(historyID)
	if err != nil {
		return err
	}
	if err := s.Vault.DeleteStored(h.VaultAccount); err != nil {
		return err
	}
	_, err = s.DB.DeleteSecretHistory(historyID)
	return err
}

func (s *Service) replaced(id string) {
	if s.Replaced != nil {
		s.Replaced(id)
	}
}

// RotatePassword writes the new value to the vault and bumps last_rotated_at.
func (s *Service) RotatePassword(id, newPassword string) (*store.CredentialRef, error) {
	if newPassword == "" {
		return nil, fmt.Errorf("validation: password is empty")
	}
	cred, err := s.DB.GetCredential(id)
	if err != nil {
		return nil, err
	}
	if cred.Kind != store.CredPassword {
		return nil, fmt.Errorf("rotate_password only works on password credentials")
	}
	vk := VaultAccountKey(cred.ID)
	if cred.VaultKey != nil {
		vk = *cred.VaultKey
	}
	// Snapshot the OLD value (if any) before we overwrite it. Must
	// run BEFORE Put so the value we read is still the previous one.
	s.snapshotPreviousSecret(id, vk, "password rotated")
	if err := s.Vault.Put(vk, newPassword); err != nil {
		return nil, err
	}
	s.replaced(id)
	if cred.VaultKey == nil {
		if err := s.DB.SetCredentialVaultKey(id, vk); err != nil {
			return nil, err
		}
	}
	if err := s.DB.TouchCredentialRotated(id); err != nil {
		return nil, err
	}
	_, _ = s.DB.AppendHistory(id, "password rotated", "user", false)
	return s.DB.GetCredential(id)
}

// RotateAPIToken replaces the token id (config) and/or the token
// secret (vault) for an api_token credential. Pass tokenID=nil to
// leave the id unchanged; pass an empty newSecret to leave the
// vault secret unchanged. At least one must be set.
func (s *Service) RotateAPIToken(id string, tokenID *string, newSecret string) (*store.CredentialRef, error) {
	cred, err := s.DB.GetCredential(id)
	if err != nil {
		return nil, err
	}
	if cred == nil {
		return nil, fmt.Errorf("credential %s not found", id)
	}
	if cred.Kind != store.CredAPIToken {
		return nil, fmt.Errorf("rotate_api_token only works on api_token credentials")
	}
	if tokenID == nil && newSecret == "" {
		return nil, fmt.Errorf("validation: nothing to rotate")
	}

	if tokenID != nil {
		cfg := map[string]any{}
		for k, v := range cred.Config {
			cfg[k] = v
		}
		cfg["token_id"] = *tokenID
		if _, err := s.DB.UpdateCredential(store.UpdateCredential{
			ID:     id,
			Config: &cfg,
		}); err != nil {
			return nil, err
		}
	}

	if newSecret != "" {
		vk := VaultAccountKey(cred.ID)
		if cred.VaultKey != nil {
			vk = *cred.VaultKey
		}
		s.snapshotPreviousSecret(id, vk, "api token secret rotated")
		if err := s.Vault.Put(vk, newSecret); err != nil {
			return nil, err
		}
		if cred.VaultKey == nil {
			if err := s.DB.SetCredentialVaultKey(id, vk); err != nil {
				return nil, err
			}
		}
		if err := s.DB.TouchCredentialRotated(id); err != nil {
			return nil, err
		}
		_, _ = s.DB.AppendHistory(id, "api token secret rotated", "user", false)
	} else if tokenID != nil {
		_, _ = s.DB.AppendHistory(id, "api token id updated", "user", false)
	}

	return s.DB.GetCredential(id)
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	return p
}
