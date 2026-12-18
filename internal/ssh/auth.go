package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"slices"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
	"ssh-tool/internal/totp"
)

// ErrVaultLocked is returned by ResolveAuth (via resolvePassword /
// resolveKey) when the credential's secret is missing because the
// vault is currently locked. The caller (the SSH connect path)
// turns this into a typed event the frontend can act on: re-open
// the unlock gate, then offer to retry the connect.
type ErrVaultLockedT struct {
	CredentialName string
}

func (e *ErrVaultLockedT) Error() string {
	if e.CredentialName != "" {
		return "vault is locked - credential " + e.CredentialName + " can't be decrypted"
	}
	return "vault is locked"
}

// IsVaultLocked reports whether err in its chain is an
// ErrVaultLockedT, so the SSH layer can fail-fast with a typed
// signal instead of treating it as a generic resolve error.
func IsVaultLocked(err error) bool {
	if err == nil {
		return false
	}
	_, ok := err.(*ErrVaultLockedT)
	return ok
}

// ContainsVaultLocked walks the error chain (errors.Is would also
// work but ErrVaultLockedT isn't a sentinel - it carries the
// credential name as state) to find an ErrVaultLockedT anywhere
// in the wrap stack. Used by app.go after Connect() returns to
// decide whether to emit the typed "vault locked during connect"
// event.
func ContainsVaultLocked(err error) bool {
	for err != nil {
		if _, ok := err.(*ErrVaultLockedT); ok {
			return true
		}
		// Standard library unwrap.
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// UsernamePromptHook, when set by the host (app.go), asks the user for a
// username interactively when a hop has none configured - so a connection can
// be left without a fixed user (e.g. one key shared across several server
// accounts) and the user is prompted at connect time instead of failing.
// label identifies the hop. An error (or empty username) aborts the connect.
// ctx is the connect attempt: the prompt gives up when it is cancelled.
// Wired as a package var like the host-key challenge, so the ssh layer stays
// decoupled from the event/IPC plumbing.
var UsernamePromptHook func(ctx context.Context, label, host string, port int) (string, error)

// TargetAuthHook, when set by the host (app.go), may supply an auth method
// tried before the configured ones on a direct (single-hop) connect: the
// app uses it for a NetBird SSH server that takes a JWT as the password.
// nil method = nothing to add; an error aborts the connect. progress
// reports a long wait (a browser login).
var TargetAuthHook func(ctx context.Context, settings *store.ResolvedSettings, host string, port int, progress func(string)) (ssh.AuthMethod, error)

// InteractiveAuthPrompt carries one server-issued challenge to the user.
type InteractiveAuthPrompt struct {
	// Echo reports whether the answer should be shown as typed (name entry)
	// versus masked (password / verification code).
	Echo bool
	Text string
}

// InteractiveAuthHook, when set by the host, answers a server's
// keyboard-interactive (and plain password) challenges - so a server that
// requires a typed password and/or a 2FA code (PAM: publickey,password,
// keyboard-interactive) can be reached without pre-storing the secret, and so a
// stored key that the server rejects falls back to a live prompt. It is only
// consulted AFTER the configured methods (key / stored password / opkssh) have
// been offered, because it is appended last in the method list. name/instruction
// are the server's, echos pair 1:1 with prompts; the returned answers must
// pair 1:1 with prompts too. label identifies the hop for the UI.
//
// user is the account being authenticated, so the prompt can say whose
// password it wants. It is read when the challenge arrives rather than
// when the method is built, because a hop with no configured username
// has one prompted for in between.
var InteractiveAuthHook func(label, host string, port int, user, name, instruction string, prompts []InteractiveAuthPrompt) (answers []string, err error)

// AuthMaterial is the resolved per-hop authentication state, ready to be
// turned into ssh.AuthMethod values.
type AuthMaterial struct {
	Password string
	Signers  []ssh.Signer // public-key / cert auth
	Agent    agent.ExtendedAgent
	// TOTP is the one-time-code secret (otpauth URI or base32) of the
	// external item the credential points at, "" when it has none. Used to
	// answer a keyboard-interactive verification-code question.
	TOTP string
	// agentConn is the agent connection behind Agent; Close releases it.
	agentConn io.Closer
}

// Close releases what the material holds open (an agent connection) once
// the handshakes that use it are done. Nil-safe; the material is unusable
// for new handshakes after it.
func (m *AuthMaterial) Close() {
	if m != nil && m.agentConn != nil {
		_ = m.agentConn.Close()
	}
}

// ToAuthMethods turns the resolved material into the slice of AuthMethods
// that ssh.ClientConfig wants. Order matters - we try the strongest method
// first.
func (m *AuthMaterial) ToAuthMethods() []ssh.AuthMethod {
	methods := m.KeyMethods()
	if m.Password != "" {
		methods = append(methods, ssh.Password(m.Password))
	}
	return methods
}

// KeyMethods is ToAuthMethods without the password: for the target hop,
// whose password goes into passwordSequence with the connection's own.
func (m *AuthMaterial) KeyMethods() []ssh.AuthMethod {
	if m == nil {
		return nil
	}
	var methods []ssh.AuthMethod
	if len(m.Signers) > 0 {
		methods = append(methods, ssh.PublicKeys(m.Signers...))
	}
	if m.Agent != nil {
		methods = append(methods, ssh.PublicKeysCallback(m.Agent.Signers))
	}
	return methods
}

var errNoMorePasswords = errors.New("no more passwords to try")

// passwordSequence offers several passwords as ONE "password" auth method,
// tried in order, then the interactive prompt (nil = none).
//
// x/crypto never retries a method name that already failed: with two
// ssh.Password methods in the list the second is skipped, so a
// connection's own password behind a folder credential's password never
// reached the server ("attempted methods [none password]"), and the
// password prompt fallback was dead whenever a stored password was wrong.
// Empty and repeated passwords are dropped.
func passwordSequence(passwords []string, prompt func() (string, error)) ssh.AuthMethod {
	var list []string
	for _, p := range passwords {
		if p != "" && !slices.Contains(list, p) {
			list = append(list, p)
		}
	}
	n := len(list)
	if prompt != nil {
		n++
	}
	if n == 0 {
		return nil
	}
	i := 0
	return ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
		defer func() { i++ }()
		switch {
		case i < len(list):
			return list[i], nil
		case i == len(list) && prompt != nil:
			return prompt()
		}
		return "", errNoMorePasswords
	}), n)
}

// targetAuthMethods assembles the target hop's methods: key-based ones from
// the credential, then every stored password (the connection's own first -
// it is the more specific setting - then the credential's) as a single
// password method that ends in the interactive prompt, then
// keyboard-interactive. With no stored password, keyboard-interactive
// comes before the password prompt, as it always did.
func targetAuthMethods(m *AuthMaterial, override *string, interactive bool, label, host string, port int, userFn func() string) []ssh.AuthMethod {
	methods := m.KeyMethods()
	var stored []string
	if override != nil {
		stored = append(stored, *override)
	}
	if m != nil {
		stored = append(stored, m.Password)
	}
	fill := &kiAutofill{}
	if len(stored) > 0 {
		fill.password = stored[0]
		if fill.password == "" && len(stored) > 1 {
			fill.password = stored[1]
		}
	}
	if m != nil {
		fill.totp = m.TOTP
	}
	var ki ssh.AuthMethod
	var prompt func() (string, error)
	if interactive && InteractiveAuthHook != nil {
		ki = interactiveKI(label, host, port, userFn, fill)
		prompt = interactivePasswordPrompt(label, host, port, userFn)
	} else if fill.totp != "" || fill.password != "" {
		// No one to ask, but a server that asks for its password (or a
		// code) through keyboard-interactive can still be answered; a
		// question it cannot answer fails, it never prompts.
		fill.noPrompt = true
		ki = interactiveKI(label, host, port, userFn, fill)
	}
	if passwordSequence(stored, nil) != nil { // any stored password
		methods = append(methods, passwordSequence(stored, prompt))
		if ki != nil {
			methods = append(methods, ki)
		}
		return methods
	}
	if ki != nil {
		methods = append(methods, ki)
	}
	if pw := passwordSequence(nil, prompt); pw != nil {
		methods = append(methods, pw)
	}
	return methods
}

// interactiveAuthMethods returns the live-prompt fallback methods for a hop,
// backed by InteractiveAuthHook. Appended LAST so key / stored-password /
// opkssh are tried first and the user is only prompted when those fail or the
// server demands keyboard-interactive. Returns nil when no hook is set.
//
// Both keyboard-interactive and a plain password callback are offered: a PAM
// "publickey,password,keyboard-interactive" server drives the former (it can
// carry a password prompt AND a 2FA code); a server offering only "password"
// with no stored secret is covered by the latter.
// userFn is called at challenge time rather than taking a username up
// front: when a hop has no configured user, one is prompted for after
// these methods are built but before the server ever challenges.
func interactiveAuthMethods(label, host string, port int, userFn func() string) []ssh.AuthMethod {
	if InteractiveAuthHook == nil {
		return nil
	}
	return []ssh.AuthMethod{
		interactiveKI(label, host, port, userFn, nil),
		ssh.PasswordCallback(interactivePasswordPrompt(label, host, port, userFn)),
	}
}

// interactiveKI answers keyboard-interactive challenges: questions fill can
// answer (stored password, verification code from the item's TOTP) are
// answered without asking, the rest go to InteractiveAuthHook. With no hook,
// a challenge fill cannot fully answer fails the method. fill may be nil.
func interactiveKI(label, host string, port int, userFn func() string, fill *kiAutofill) ssh.AuthMethod {
	if userFn == nil {
		userFn = func() string { return "" }
	}
	return ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		if len(questions) == 0 {
			// The protocol allows an info-only exchange with no questions; a
			// nil answer set acknowledges it without prompting the user.
			return nil, nil
		}
		answers, missing := fill.answer(questions, echos)
		if len(missing) == 0 {
			return answers, nil
		}
		if InteractiveAuthHook == nil || (fill != nil && fill.noPrompt) {
			return nil, fmt.Errorf("server asked %q and nobody can answer", questions[missing[0]])
		}
		prompts := make([]InteractiveAuthPrompt, len(missing))
		for j, i := range missing {
			echo := false
			if i < len(echos) {
				echo = echos[i]
			}
			prompts[j] = InteractiveAuthPrompt{Echo: echo, Text: questions[i]}
		}
		got, err := InteractiveAuthHook(label, host, port, userFn(), name, instruction, prompts)
		if err != nil {
			return nil, err
		}
		for j, i := range missing {
			if j < len(got) {
				answers[i] = got[j]
			}
		}
		return answers, nil
	})
}

// kiAutofill answers the keyboard-interactive questions the connection can
// answer itself. Each kind is used once per connect: a code or password the
// server rejected is not offered again (a retry loop could lock the account),
// the next round goes to the user.
type kiAutofill struct {
	password string
	totp     string
	now      func() time.Time // nil = time.Now; tests pin it
	// noPrompt: a non-interactive path (a jump hop, batch); an unanswered
	// question is an error, not a prompt.
	noPrompt bool

	pwUsed, totpUsed bool
}

var (
	otpQuestionRe = regexp.MustCompile(`(?i)verification code|one[- ]?time|\botp\b|totp|authenticator|2fa|two[- ]factor|\bmfa\b`)
	pwQuestionRe  = regexp.MustCompile(`(?i)password`)
	pwChangeRe    = regexp.MustCompile(`(?i)\bnew\b|retype|again|confirm|current|old`)
)

// answer returns an answer slice the size of questions plus the indexes it
// could not fill. Echoed questions (a username, a menu choice) are never
// filled.
func (f *kiAutofill) answer(questions []string, echos []bool) ([]string, []int) {
	answers := make([]string, len(questions))
	var missing []int
	if f == nil {
		for i := range questions {
			missing = append(missing, i)
		}
		return answers, missing
	}
	usedPw, usedTotp := false, false
	for i, q := range questions {
		echo := i < len(echos) && echos[i]
		switch {
		case echo:
		case f.totp != "" && !f.totpUsed && otpQuestionRe.MatchString(q):
			sp, err := totp.Parse(f.totp)
			if err != nil {
				log.Printf("ssh: stored TOTP unusable: %v", err)
				break
			}
			now := time.Now
			if f.now != nil {
				now = f.now
			}
			answers[i] = sp.Code(now())
			usedTotp = true
			continue
		case f.password != "" && !f.pwUsed && pwQuestionRe.MatchString(q) &&
			!pwChangeRe.MatchString(q) && !otpQuestionRe.MatchString(q):
			answers[i] = f.password
			usedPw = true
			continue
		}
		missing = append(missing, i)
	}
	f.pwUsed = f.pwUsed || usedPw
	f.totpUsed = f.totpUsed || usedTotp
	return answers, missing
}

func interactivePasswordPrompt(label, host string, port int, userFn func() string) func() (string, error) {
	if userFn == nil {
		userFn = func() string { return "" }
	}
	return func() (string, error) {
		answers, err := InteractiveAuthHook(label, host, port, userFn(), "", "",
			[]InteractiveAuthPrompt{{Echo: false, Text: "Password:"}})
		if err != nil {
			return "", err
		}
		if len(answers) == 0 {
			return "", fmt.Errorf("no password provided")
		}
		return answers[0], nil
	}
}

// InlineAuthMethods builds SSH auth methods from raw secret material that
// isn't backed by a tree credential - used by SFTP sync, where the auth has
// to be typed in directly so a fresh machine can bootstrap (the tree
// credential it would otherwise reference doesn't exist until after the
// first pull). Exactly one of password / keyPEM is expected; an encrypted
// key needs keyPassphrase. Returns an error if neither is usable.
func InlineAuthMethods(password, keyPEM, keyPassphrase string) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if keyPEM != "" {
		var signer ssh.Signer
		var err error
		if keyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(keyPEM), []byte(keyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(keyPEM))
		}
		if err != nil {
			return nil, fmt.Errorf("parse private key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if password != "" {
		methods = append(methods, ssh.Password(password))
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("no usable auth material (need a password or a private key)")
	}
	return methods, nil
}

// KeepassResolveHook, when set by the host (app.go), resolves a credential's
// KeePass reference to its secret. Wired as a package var - like BrowserOpenHook
// (gotcha 22) - so the ssh layer routes through the KeePass manager without
// importing it or the manager reaching into every ResolveAuth call site.
// Returns the secret and whether the credential actually carried a keepass_ref
// (handled=false => not a KeePass credential, fall through to the normal path).
var KeepassResolveHook func(cred *store.CredentialRef) (secret string, handled bool, err error)

// BitwardenResolveHook is the Vaultwarden / Bitwarden sibling of
// KeepassResolveHook: it resolves a credential's bitwarden_ref to its secret via
// the Bitwarden manager. Same contract (handled=false => not a Bitwarden
// credential, fall through).
var BitwardenResolveHook func(cred *store.CredentialRef) (secret string, handled bool, err error)

// InfisicalResolveHook is the Infisical sibling: it resolves a credential's
// infisical_ref to its secret via the Infisical manager (a single server-side-
// decrypted read). Same contract (handled=false => not an Infisical credential,
// fall through).
var InfisicalResolveHook func(cred *store.CredentialRef) (secret string, handled bool, err error)

// TOTPSecretHook, when set by the host, returns the TOTP secret of the
// external item (Bitwarden / KeePass) a credential points at, or "" when it
// has none. Errors are swallowed by the host: a missing code only means the
// user is asked for it.
var TOTPSecretHook func(cred *store.CredentialRef) string

// ResolveAuth turns a credential reference into AuthMaterial. Side-effecting
// for `opkssh` (may run the OIDC login) and `agent` (opens UDS connection).
// ctx cancels an in-flight opkssh OIDC login; the other kinds ignore it.
func ResolveAuth(ctx context.Context, cred *store.CredentialRef, vault *creds.Vault, progress func(string)) (*AuthMaterial, error) {
	// A credential carrying a KeePass reference resolves through the hook
	// regardless of its kind: a "password" cred yields a password auth method,
	// a "key" cred yields a signer. The secret is pulled from the .kdbx in
	// memory and never persisted.
	if KeepassResolveHook != nil {
		secret, handled, err := KeepassResolveHook(cred)
		if err != nil {
			return nil, err
		}
		if handled {
			return withTOTP(externalAuthMaterial(cred, secret))(cred)
		}
	}
	// A credential carrying a Bitwarden reference resolves the same way, from the
	// server's decrypted vault in memory.
	if BitwardenResolveHook != nil {
		secret, handled, err := BitwardenResolveHook(cred)
		if err != nil {
			return nil, err
		}
		if handled {
			return withTOTP(externalAuthMaterial(cred, secret))(cred)
		}
	}
	// A credential carrying an Infisical reference resolves the same way, from a
	// single server-side-decrypted read.
	if InfisicalResolveHook != nil {
		secret, handled, err := InfisicalResolveHook(cred)
		if err != nil {
			return nil, err
		}
		if handled {
			return withTOTP(externalAuthMaterial(cred, secret))(cred)
		}
	}
	switch cred.Kind {
	case store.CredPassword:
		return resolvePassword(cred, vault)
	case store.CredKey:
		return resolveKey(cred, vault)
	case store.CredAgent:
		return resolveAgent(cred)
	case store.CredOpkssh:
		return resolveOpkssh(ctx, cred, vault, progress)
	case store.CredVault:
		return nil, fmt.Errorf("vault credential type not yet supported")
	default:
		return nil, fmt.Errorf("unknown credential kind: %s", cred.Kind)
	}
}

// applyOTPRef points the target hop's TOTP at the settings' otp_ref
// credential, which wins over the auth credential's own item. A missing or
// unreadable source leaves the code to the user.
func applyOTPRef(db *store.DB, settings *store.ResolvedSettings, m *AuthMaterial) *AuthMaterial {
	if settings == nil || settings.OTPRef == nil || TOTPSecretHook == nil || db == nil {
		return m
	}
	cred, err := db.GetCredential(*settings.OTPRef)
	var refErr *store.CatalogRefError
	if errors.As(err, &refErr) {
		// A catalog slot for the code that is not bound here: the code is
		// the user's to type, not the auth credential's own item (that
		// would be another source than the one the catalog names).
		log.Printf("ssh: one-time code: %v", err)
		if m != nil {
			m.TOTP = ""
		}
		return m
	}
	if err != nil {
		log.Printf("ssh: one-time code credential %s: %v", *settings.OTPRef, err)
		return m
	}
	secret := TOTPSecretHook(cred)
	if secret == "" {
		log.Printf("ssh: one-time code credential %s has no TOTP", cred.Name)
		return m
	}
	if m == nil {
		m = &AuthMaterial{}
	}
	m.TOTP = secret
	return m
}

// withTOTP attaches the external item's TOTP secret to resolved material.
func withTOTP(m *AuthMaterial, err error) func(*store.CredentialRef) (*AuthMaterial, error) {
	return func(cred *store.CredentialRef) (*AuthMaterial, error) {
		if err == nil && m != nil && TOTPSecretHook != nil {
			m.TOTP = TOTPSecretHook(cred)
		}
		return m, err
	}
}

// externalAuthMaterial turns a secret pulled from an external backend (KeePass,
// Bitwarden, or Infisical) into auth material. For a key credential the secret
// is a PEM private key; for anything else it is treated as a password.
func externalAuthMaterial(cred *store.CredentialRef, secret string) (*AuthMaterial, error) {
	if secret == "" {
		return nil, fmt.Errorf("external credential %s resolved to an empty secret", cred.Name)
	}
	if cred.Kind == store.CredKey {
		signer, err := ssh.ParsePrivateKey([]byte(secret))
		if err != nil {
			if _, missing := err.(*ssh.PassphraseMissingError); missing {
				return nil, fmt.Errorf("external key %s is passphrase-protected; store an unencrypted key or the passphrase separately", cred.Name)
			}
			return nil, fmt.Errorf("parse external key %s: %w", cred.Name, err)
		}
		return &AuthMaterial{Signers: []ssh.Signer{signer}}, nil
	}
	return &AuthMaterial{Password: secret}, nil
}

func resolvePassword(cred *store.CredentialRef, vault *creds.Vault) (*AuthMaterial, error) {
	if cred.VaultKey == nil {
		return nil, fmt.Errorf("password has no vault_key")
	}
	pw, ok, err := vault.Get(*cred.VaultKey)
	if err != nil {
		return nil, fmt.Errorf("vault get: %w", err)
	}
	if !ok {
		// Distinguish vault-locked from secret-missing - the locked
		// case is recoverable (unlock + retry) while a genuinely
		// absent secret needs a credential edit.
		if vault.Status().Kind == creds.StatusLocked {
			return nil, &ErrVaultLockedT{CredentialName: cred.Name}
		}
		return nil, fmt.Errorf("password missing in vault")
	}
	return &AuthMaterial{Password: pw}, nil
}

func resolveKey(cred *store.CredentialRef, vault *creds.Vault) (*AuthMaterial, error) {
	switch cred.StorageMode {
	case store.StorageManaged:
		if cred.VaultKey == nil {
			return nil, fmt.Errorf("managed key has no vault_key")
		}
		keyText, ok, err := vault.Get(*cred.VaultKey)
		if err != nil {
			return nil, fmt.Errorf("vault get: %w", err)
		}
		if !ok {
			if vault.Status().Kind == creds.StatusLocked {
				return nil, &ErrVaultLockedT{CredentialName: cred.Name}
			}
			return nil, fmt.Errorf("key missing in vault")
		}
		signer, err := ssh.ParsePrivateKey([]byte(keyText))
		if err != nil {
			// Managed keys are typically unencrypted because we either
			// generated them without a passphrase or imported after
			// decrypt. If it IS encrypted somehow, surface a clear msg.
			if _, missing := err.(*ssh.PassphraseMissingError); missing {
				return nil, fmt.Errorf("managed key is encrypted but passphrase storage not yet wired")
			}
			return nil, fmt.Errorf("parse managed key: %w", err)
		}
		return &AuthMaterial{Signers: []ssh.Signer{signer}}, nil

	case store.StorageFileRef:
		path, _ := cred.Config["key_path"].(string)
		if path == "" {
			return nil, fmt.Errorf("file_ref key has no key_path in config")
		}
		bytes, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		// Try unencrypted first; fall back to passphrase from vault.
		signer, err := ssh.ParsePrivateKey(bytes)
		if err != nil {
			if _, missing := err.(*ssh.PassphraseMissingError); missing {
				if cred.VaultKey == nil {
					return nil, fmt.Errorf("encrypted key %s needs passphrase in vault", path)
				}
				pass, ok, vErr := vault.Get(*cred.VaultKey)
				if vErr != nil {
					return nil, fmt.Errorf("vault get passphrase: %w", vErr)
				}
				if !ok {
					return nil, fmt.Errorf("passphrase missing in vault for %s", path)
				}
				signer, err = ssh.ParsePrivateKeyWithPassphrase(bytes, []byte(pass))
				if err != nil {
					return nil, fmt.Errorf("decrypt %s: %w", path, err)
				}
			} else {
				return nil, fmt.Errorf("parse %s: %w", path, err)
			}
		}
		return &AuthMaterial{Signers: []ssh.Signer{signer}}, nil

	case store.StorageExternal:
		return nil, fmt.Errorf("key credential in 'external' mode is unsupported")
	}
	return nil, fmt.Errorf("unknown storage mode: %s", cred.StorageMode)
}

func resolveAgent(cred *store.CredentialRef) (*AuthMaterial, error) {
	configured, _ := cred.Config["socket_path"].(string)
	sockPath := agentPath(configured)
	if sockPath == "" {
		return nil, fmt.Errorf("SSH_AUTH_SOCK not set and no socket_path configured")
	}
	// Refuse to sign through a socket that isn't owned by us or sits
	// in a world-writable parent - see agent_validate_unix.go for the
	// rationale and the exact ruleset. No-op on Windows where the
	// agent is a named pipe and ACLs are OS-managed.
	if err := validateAgentSocket(sockPath); err != nil {
		return nil, fmt.Errorf("agent socket rejected: %w", err)
	}
	conn, err := dialAgent(sockPath)
	if err != nil {
		return nil, fmt.Errorf("agent dial %s: %w", sockPath, err)
	}
	return &AuthMaterial{Agent: agent.NewClient(conn), agentConn: conn}, nil
}

func resolveOpkssh(ctx context.Context, cred *store.CredentialRef, vault *creds.Vault, progress func(string)) (*AuthMaterial, error) {
	cfg, err := ParseOpksshConfig(cred)
	if err != nil {
		return nil, err
	}
	auth, err := EnsureFreshCert(ctx, cfg, vault, progress)
	if err != nil {
		return nil, err
	}
	return &AuthMaterial{Signers: []ssh.Signer{auth.Signer}}, nil
}

// hopPasswordMethods builds a jump hop's methods the way the connection
// would authenticate as a target, without a prompt: keys, then its own
// stored password (a saved bastion connection's, hop.VaultAccount) and the
// credential's as one password method, then keyboard-interactive answered
// from those and the credential's TOTP. A hop with neither material nor a
// stored password keeps the methods it has.
func hopPasswordMethods(h hop, vault *creds.Vault, m *AuthMaterial, methods []ssh.AuthMethod) []ssh.AuthMethod {
	pw := hopPassword(h, vault)
	if pw == "" && m == nil {
		return methods
	}
	if m != nil && h.TargetAuth && m.TOTP != "" {
		// The target's credential, inherited: its password and keys as
		// before, not its second factor.
		cp := *m
		cp.TOTP = ""
		m = &cp
	}
	var override *string
	if pw != "" {
		override = &pw
	}
	return targetAuthMethods(m, override, false, h.Label, h.Hostname, int(h.Port), nil)
}

// hopPassword is a jump hop's own stored password, "" when it has none or
// the vault cannot give it.
func hopPassword(h hop, vault *creds.Vault) string {
	if h.VaultAccount == "" || vault == nil {
		return ""
	}
	pw, ok, err := vault.Get(h.VaultAccount)
	if err != nil || !ok {
		return ""
	}
	return pw
}

// hopHasPassword reports whether hopPasswordMethods has a password to add.
func hopHasPassword(h hop, vault *creds.Vault) bool { return hopPassword(h, vault) != "" }
