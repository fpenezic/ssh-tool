package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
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
// hop says which server asks. An error (or an empty reply User) aborts the
// connect. ctx is the connect attempt: the prompt gives up when it is
// cancelled. Wired as a package var like the host-key challenge, so the ssh
// layer stays decoupled from the event/IPC plumbing.
var UsernamePromptHook func(ctx context.Context, hop PromptHop) (PromptReply, error)

// PromptHop says which server of a connect a prompt is for.
type PromptHop struct {
	Label string
	Host  string
	Port  int
	User  string // the account being authenticated, "" when not known
	// Name, Step and Steps place a jump host in the chain ("jump host 1 of
	// 2"); Step is 0 for the connection's own host. Name is "" for a hop
	// typed as an address.
	Name        string
	Step, Steps int
	// ConnectionID is the saved connection a jump host stands for: what is
	// typed for the hop can be saved on it. "" when there is none.
	ConnectionID string
	// CanSwitchUser: the connect can start the hop over as another user
	// (PromptReply.User). Not set by VPN logins, which use the same prompt.
	CanSwitchUser bool
	// Switched: User was typed at an earlier password prompt of this connect
	// in place of the configured one.
	Switched bool
	// What was offered before this prompt and refused: the credential's key,
	// a stored password.
	CredentialID                string
	KeyRefused, PasswordRefused bool
}

// PromptReply is what the user answered.
type PromptReply struct {
	Answers []string
	// User is the username typed at a username prompt. At a password prompt
	// it is set when the user changed the account: the hop is then dialled
	// again as that user, with the password from Answers.
	User string
	// Commit, when not nil, stores what the user asked to keep, in place of
	// an earlier prompt's. It is called once the hop let them in, so a typo
	// that fails to log in is not kept.
	Commit func()
}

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
// pair 1:1 with prompts too.
//
// hop.User is the account being authenticated, so the prompt can say whose
// password it wants. It is read when the challenge arrives rather than
// when the method is built, because a hop with no configured username
// has one prompted for in between.
// ctx is the connect attempt, as for UsernamePromptHook.
var InteractiveAuthHook func(ctx context.Context, hop PromptHop, name, instruction string, prompts []InteractiveAuthPrompt) (PromptReply, error)

type promptsKey struct{}

// WithPrompts marks ctx as a connect the user can be asked during. Jump
// hosts prompt only then: the same dial code serves batch runs, health
// checks and other callers with nobody in front of them.
func WithPrompts(ctx context.Context) context.Context {
	return context.WithValue(ctx, promptsKey{}, true)
}

// WithoutPrompts marks a connect nobody started by hand (a redial after a
// drop): Connect leaves its jump hosts quiet then.
func WithoutPrompts(ctx context.Context) context.Context {
	return context.WithValue(ctx, promptsKey{}, false)
}

// PromptsAllowed reports whether ctx came through WithPrompts.
func PromptsAllowed(ctx context.Context) bool {
	v, _ := ctx.Value(promptsKey{}).(bool)
	return v
}

// errSwitchUser ends a handshake because the user changed the account at
// its password prompt; the dial loop starts the hop over (hopLogin.next).
var errSwitchUser = errors.New("signing in as another user")

// typedLogin is a login typed at a hop's prompt for another account than
// the configured one. The hop is dialled again with it.
type typedLogin struct {
	password string
	commit   func()
	// hostKey is the server key accepted in the attempt the account was
	// changed in; the same one is not asked about again seconds later.
	hostKey []byte
}

// hopLogin is one attempt to log in to a hop: what its prompts show, and
// what came out of them.
type hopLogin struct {
	ctx context.Context
	hop PromptHop
	// user is read at challenge time (see InteractiveAuthHook).
	user func() string

	mu         sync.Mutex
	commit     func()
	userCommit func() // the username prompt's
	next       *typedLogin
	as         string
	hostKey    []byte // the key accepted in this attempt
	stop       error  // set once a prompt was cancelled or the account changed

	credentialID string
	keysSent     bool // the credential had keys, and they were tried
	keyRefused   bool
	pwRefused    bool        // a stored password was
	fill         *kiAutofill // what answers the server's own questions
	// Whether the credential is what let the hop in: by the method on its way
	// to the server, or by one the server took and wanted more after.
	byCred, tookCred bool

	// What a check reads when the login was not finished (asksMore).
	unanswered bool // the server asked something nothing is saved for
	partial    int  // methods the server took and wants more after
	rejected   int  // methods it refused since the last of those
	triedThen  int
}

// asksMore reports that the login ended because the server wants something
// nothing is saved for (a one-time code), not because it refused what is.
// err is how the handshake ended: a lost connection, or a server that hangs up
// at a refused password, is neither.
func (l *hopLogin) asksMore(err error) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.unanswered || l.partial > 0 && l.rejected == 0 && strings.Contains(err.Error(), "no supported methods remain")
}

// nextMethod ends the handshake (ssh.ClientConfig.AuthCallback) once a prompt was
// cancelled or the account changed. An error from one auth method is not
// enough: x/crypto goes on to the next method the server takes, which
// would ask again, or send a stored password for the account just left.
func (l *hopLogin) nextMethod(c *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c != nil {
		if n := len(c.PartialSuccessMethods); n > l.partial {
			l.partial, l.triedThen = n, len(c.TriedMethods)
			l.tookCred = l.tookCred || l.byCred
		}
		l.byCred = false // the next method says so itself
		l.rejected = len(c.TriedMethods) - l.triedThen
		l.keyRefused = l.keysSent && slices.Contains(c.TriedMethods, "publickey")
	}
	return nil, l.stop
}

// checkHostKey wraps the connect's host key check. prev is the login that
// started this attempt, nil for the first one.
func (l *hopLogin) checkHostKey(inner ssh.HostKeyCallback, prev *typedLogin) ssh.HostKeyCallback {
	return func(host string, remote net.Addr, key ssh.PublicKey) error {
		k := key.Marshal()
		if prev == nil || !bytes.Equal(prev.hostKey, k) {
			if err := inner(host, remote, key); err != nil {
				return err
			}
		}
		l.mu.Lock()
		l.hostKey = k
		l.mu.Unlock()
		return nil
	}
}

// ask runs one challenge through InteractiveAuthHook.
func (l *hopLogin) ask(name, instruction string, prompts []InteractiveAuthPrompt) ([]string, error) {
	hop := l.hop
	if l.user != nil {
		hop.User = l.user()
	}
	if !hop.Switched {
		l.mu.Lock()
		hop.CredentialID, hop.KeyRefused, hop.PasswordRefused = l.credentialID, l.keyRefused, l.pwRefused
		l.mu.Unlock()
	}
	ctx := l.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	r, err := InteractiveAuthHook(ctx, hop, name, instruction, prompts)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.stop = err
		return nil, err
	}
	if r.User != "" && r.User != hop.User && len(r.Answers) > 0 {
		l.as, l.stop = r.User, errSwitchUser
		l.next = &typedLogin{password: r.Answers[0], commit: r.Commit, hostKey: l.hostKey}
		return nil, errSwitchUser
	}
	if r.Commit != nil {
		l.commit = r.Commit
	}
	return r.Answers, nil
}

// offers notes what the hop's credential brings, for hop.KeyRefused.
func (l *hopLogin) offers(credentialID string, m *AuthMaterial) {
	l.mu.Lock()
	l.credentialID = credentialID
	l.mu.Unlock()
	m.keysOffered = func(n int) {
		if n == 0 { // an agent that is locked or empty
			return
		}
		l.sends(true)
		l.mu.Lock()
		l.keysSent = true
		l.mu.Unlock()
	}
}

// sends notes whether what goes to the server now is the credential's.
func (l *hopLogin) sends(credential bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.byCred = credential
	l.mu.Unlock()
}

// byCredential reports, once the hop let them in, whether the credential did
// it: not the host's own password, nor one that was typed.
func (l *hopLogin) byCredential() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.byCred || l.tookCred
}

func (l *hopLogin) refusePassword() {
	l.mu.Lock()
	l.pwRefused = true
	l.mu.Unlock()
}

// typedUser keeps the commit of the hop's username prompt; a later password
// prompt adds its own.
func (l *hopLogin) typedUser(commit func()) {
	l.mu.Lock()
	l.userCommit = commit
	l.mu.Unlock()
}

// switched returns the account the user changed to, if they did.
func (l *hopLogin) switched() (string, *typedLogin, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.as, l.next, l.next != nil
}

// done stores what the user asked to keep, once the hop let them in.
func (l *hopLogin) done() {
	l.mu.Lock()
	user, login := l.userCommit, l.commit
	l.userCommit, l.commit = nil, nil
	l.mu.Unlock()
	if user != nil {
		user()
	}
	if login != nil {
		login()
	}
}

// AuthMaterial is the resolved per-hop authentication state, ready to be
// turned into ssh.AuthMethod values.
type AuthMaterial struct {
	Password string
	Signers  []ssh.Signer // public-key / cert auth
	Agent    agent.ExtendedAgent
	// keysOffered, if set, is told how many keys are tried.
	keysOffered func(n int)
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
		methods = append(methods, m.keyMethod(func() ([]ssh.Signer, error) { return m.Signers, nil }))
	}
	if m.Agent != nil {
		methods = append(methods, m.keyMethod(m.Agent.Signers))
	}
	return methods
}

func (m *AuthMaterial) keyMethod(signers func() ([]ssh.Signer, error)) ssh.AuthMethod {
	return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		keys, err := signers()
		if m.keysOffered != nil {
			m.keysOffered(len(keys))
		}
		return keys, err
	})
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
// Empty and repeated passwords are dropped. sends, if not nil, sees each one.
func passwordSequence(passwords []string, prompt func() (string, error), sends func(string)) ssh.AuthMethod {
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
	return ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (pw string, err error) {
		defer func() {
			i++
			if sends != nil {
				sends(pw)
			}
		}()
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
func targetAuthMethods(m *AuthMaterial, override *string, interactive bool, l *hopLogin) []ssh.AuthMethod {
	methods := m.KeyMethods()
	var stored []string
	if override != nil {
		stored = append(stored, *override)
	}
	if m != nil {
		stored = append(stored, m.Password)
	}
	// The host's own password may be the same as the credential's: a change of
	// that one leaves it as it is.
	sends := func(pw string) {
		l.sends(pw != "" && m != nil && pw == m.Password && (override == nil || pw != *override))
	}
	fill := &kiAutofill{sends: sends}
	if len(stored) > 0 {
		fill.password = stored[0]
		if fill.password == "" && len(stored) > 1 {
			fill.password = stored[1]
		}
	}
	if m != nil {
		fill.totp = m.TOTP
	}
	if l != nil {
		l.mu.Lock()
		l.fill = fill
		l.mu.Unlock()
	}
	var ki ssh.AuthMethod
	var prompt func() (string, error)
	if interactive && InteractiveAuthHook != nil {
		ki = interactiveKI(l, fill)
		prompt = interactivePasswordPrompt(l)
	} else if fill.totp != "" || fill.password != "" {
		// No one to ask, but a server that asks for its password (or a
		// code) through keyboard-interactive can still be answered; a
		// question it cannot answer fails, it never prompts.
		fill.noPrompt = true
		ki = interactiveKI(l, fill)
	}
	if passwordSequence(stored, nil, nil) != nil { // any stored password
		after := prompt
		if prompt != nil {
			after = func() (string, error) { // reached once every stored one failed
				l.refusePassword()
				return prompt()
			}
		}
		methods = append(methods, passwordSequence(stored, after, sends))
		if ki != nil {
			methods = append(methods, ki)
		}
		return methods
	}
	if ki != nil {
		methods = append(methods, ki)
	}
	if pw := passwordSequence(nil, prompt, sends); pw != nil {
		methods = append(methods, pw)
	}
	return methods
}

// interactiveKI answers keyboard-interactive challenges: questions fill can
// answer (stored password, verification code from the item's TOTP) are
// answered without asking, the rest go to InteractiveAuthHook. With no hook,
// a challenge fill cannot fully answer fails the method. fill may be nil.
func interactiveKI(l *hopLogin, fill *kiAutofill) ssh.AuthMethod {
	return ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		if len(questions) == 0 {
			// The protocol allows an info-only exchange with no questions; a
			// nil answer set acknowledges it without prompting the user.
			return nil, nil
		}
		answers, missing := fill.answer(questions, echos)
		if len(missing) == 0 {
			fill.sent(answers)
			return answers, nil
		}
		if InteractiveAuthHook == nil || l == nil || (fill != nil && fill.noPrompt) {
			if l != nil && slices.ContainsFunc(missing, func(i int) bool { return !fill.refused(i) }) {
				l.mu.Lock()
				l.unanswered = true
				l.mu.Unlock()
			}
			return nil, fmt.Errorf("server asked %q and nobody can answer", questions[missing[0]])
		}
		if fill != nil && fill.pwUsed && slices.ContainsFunc(missing, func(i int) bool { return !otpQuestionRe.MatchString(questions[i]) && fill.refused(i) }) {
			l.refusePassword()
		}
		prompts := make([]InteractiveAuthPrompt, len(missing))
		for j, i := range missing {
			echo := false
			if i < len(echos) {
				echo = echos[i]
			}
			prompts[j] = InteractiveAuthPrompt{Echo: echo, Text: questions[i]}
		}
		got, err := l.ask(name, instruction, prompts)
		if err != nil {
			return nil, err
		}
		for j, i := range missing {
			if j < len(got) {
				answers[i] = got[j]
			}
		}
		fill.sent(answers)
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
	sends    func(password string) // nil = nobody asks

	pwUsed, totpUsed bool
	// What the questions of the round are: login ones ask for the password the
	// account has, repeated ones for what was sent in a round before.
	login, repeated []bool
	// asked: a round before had a login question. renewing: one after that asked
	// for a new password, so the login is through and "Re-enter password" is
	// about the new one.
	// newLast: the round before did, in one form with the login question.
	asked, renewing, newLast bool
}

// look sorts the questions of a round.
func (f *kiAutofill) look(questions []string) {
	f.login, f.repeated = make([]bool, len(questions)), make([]bool, len(questions))
	asked, renews := false, f.renewing
	for i, q := range questions {
		switch {
		case otpQuestionRe.MatchString(q):
			f.repeated[i] = f.totpUsed
		case !pwQuestionRe.MatchString(q):
		case newPwRe.MatchString(q),
			f.newLast && reenterRe.MatchString(q) && !retryRe.MatchString(q):
			renews = true
		case !renews:
			f.login[i], asked = true, true
			// A form with old and new password that comes back may be about
			// the new one.
			f.repeated[i] = f.pwUsed && (retryRe.MatchString(q) || !f.newLast && !pwChangeRe.MatchString(q))
		}
	}
	// In one form with the login question nothing is said about that yet.
	f.renewing = f.renewing || renews && f.asked && !asked
	if renews || asked { // a round about a code leaves it
		f.newLast = renews
	}
	f.asked = f.asked || asked
}

// sent passes on the password of a round that asked for the account's; one
// about a code or a new password leaves what the one before it said.
func (f *kiAutofill) sent(answers []string) {
	if f == nil || f.sends == nil {
		return
	}
	if i := slices.Index(f.login, true); i >= 0 {
		f.sends(answers[i])
	}
}

var (
	otpQuestionRe = regexp.MustCompile(`(?i)verification code|one[- ]?time|\botp\b|totp|authenticator|2fa|two[- ]factor|\bmfa\b`)
	pwQuestionRe  = regexp.MustCompile(`(?i)password`)
	// newPwRe: about a password to come. Narrower than pwChangeRe, which also
	// matches "try again".
	newPwRe    = regexp.MustCompile(`(?i)\bnew\b|retype|\bconfirm`)
	reenterRe  = regexp.MustCompile(`(?i)re-?enter`)
	retryRe    = regexp.MustCompile(`(?i)try again|denied|incorrect|wrong|sorry`)
	pwChangeRe = regexp.MustCompile(`(?i)\bnew\b|retype|again|confirm|current|old`)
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
	f.look(questions)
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

// refused reports that question i of the round asks again for what was
// answered before: the server did not take the saved password or code.
func (f *kiAutofill) refused(i int) bool { return f != nil && f.repeated[i] }

func interactivePasswordPrompt(l *hopLogin) func() (string, error) {
	return func() (string, error) {
		answers, err := l.ask("", "", []InteractiveAuthPrompt{{Echo: false, Text: "Password:"}})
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
var BitwardenResolveHook func(ctx context.Context, cred *store.CredentialRef) (secret string, handled bool, err error)

// InfisicalResolveHook is the Infisical sibling: it resolves a credential's
// infisical_ref to its secret via the Infisical manager (a single server-side-
// decrypted read). Same contract (handled=false => not an Infisical credential,
// fall through).
var InfisicalResolveHook func(ctx context.Context, cred *store.CredentialRef) (secret string, handled bool, err error)

// TOTPSecretHook, when set by the host, returns the TOTP secret of the
// external item (Bitwarden / KeePass) a credential points at, or "" when it
// has none. Errors are swallowed by the host: a missing code only means the
// user is asked for it.
var TOTPSecretHook func(ctx context.Context, cred *store.CredentialRef) string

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
			return withTOTP(ctx, cred)(externalAuthMaterial(cred, secret))
		}
	}
	// A credential carrying a Bitwarden reference resolves the same way, from the
	// server's decrypted vault in memory.
	if BitwardenResolveHook != nil {
		secret, handled, err := BitwardenResolveHook(ctx, cred)
		if err != nil {
			return nil, err
		}
		if handled {
			return withTOTP(ctx, cred)(externalAuthMaterial(cred, secret))
		}
	}
	// A credential carrying an Infisical reference resolves the same way, from a
	// single server-side-decrypted read.
	if InfisicalResolveHook != nil {
		secret, handled, err := InfisicalResolveHook(ctx, cred)
		if err != nil {
			return nil, err
		}
		if handled {
			return withTOTP(ctx, cred)(externalAuthMaterial(cred, secret))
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
func applyOTPRef(ctx context.Context, db *store.DB, settings *store.ResolvedSettings, m *AuthMaterial) *AuthMaterial {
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
	secret := TOTPSecretHook(ctx, cred)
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
func withTOTP(ctx context.Context, cred *store.CredentialRef) func(*AuthMaterial, error) (*AuthMaterial, error) {
	return func(m *AuthMaterial, err error) (*AuthMaterial, error) {
		if err == nil && m != nil && TOTPSecretHook != nil {
			m.TOTP = TOTPSecretHook(ctx, cred)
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
			// Keys go into the vault without their passphrase
			// (creds.DecryptPrivate). One saved by an older version may
			// still have it, and that passphrase was not kept.
			if _, missing := err.(*ssh.PassphraseMissingError); missing {
				return nil, fmt.Errorf("the key %q was saved with its passphrase by an older version and cannot be opened: open it under Credentials and use Rotate key to paste it again with the passphrase", cred.Name)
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
// would authenticate as a target: keys, then its own stored password (a
// saved bastion connection's, hop.VaultAccount) and the credential's as one
// password method, then keyboard-interactive answered from those and the
// credential's TOTP. With interactive the user is asked last, as on the
// target; without it nothing prompts, and a hop with neither material nor a
// stored password keeps the methods it has.
func hopPasswordMethods(h hop, vault *creds.Vault, m *AuthMaterial, methods []ssh.AuthMethod, interactive bool, l *hopLogin) []ssh.AuthMethod {
	pw := hopPassword(h, vault)
	if pw == "" && m == nil && !interactive {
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
	return targetAuthMethods(m, override, interactive, l)
}

// typedLoginMethods are a hop's methods after the user changed the account
// at its prompt: the password just typed, then the credential's keys.
// Stored passwords and one-time codes belong to the other account and stay
// out. The password goes first: with a key ahead of it, a login that never
// checked the password would still save it. A server that wants a key first
// asks for that alone, and gets it.
func typedLoginMethods(m *AuthMaterial, t *typedLogin, l *hopLogin) []ssh.AuthMethod {
	return append(targetAuthMethods(nil, &t.password, true, l), m.KeyMethods()...)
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
