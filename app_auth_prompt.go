package main

// Interactive SSH auth prompts: a username prompt when a hop has none
// configured, and a keyboard-interactive / password fallback when the
// configured methods fail or the server demands it (PAM 2FA). Both reuse the
// host-key challenge plumbing (gotcha 9): register a channel, emit an event,
// block on the channel with a 2-minute timeout defaulting to cancel. The ssh
// layer reaches these through package-var hooks (sshlayer.UsernamePromptHook /
// InteractiveAuthHook) so it stays decoupled from the IPC.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/resolver"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// authPromptReply is what the frontend returns for one prompt exchange.
// cancelled=true (or an empty answers set on a required prompt) aborts.
type authPromptReply struct {
	answers   []string
	cancelled bool
}

// promptTimeout bounds how long a connect waits for the user before aborting,
// matching the host-key challenge timeout.
const promptTimeout = 2 * time.Minute

// UsernamePromptEvent asks the frontend to collect a username for a hop.
type UsernamePromptEvent struct {
	PromptID string `json:"prompt_id"`
	Label    string `json:"label"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	// RememberFor names the dynamic host being connected: the prompt then
	// offers to remember the username for it (answers[1] == "remember").
	RememberFor string `json:"remember_for,omitempty"`
	// RememberOff: the box starts unticked. A saved connection without a
	// username may be left that way on purpose (a login picked per connect).
	RememberOff bool `json:"remember_off,omitempty"`
	PromptJump
}

// PromptJump places a jump host in its chain, so a prompt says which of
// several servers asks. JumpStep is 0 for the connection's own host.
type PromptJump struct {
	JumpName  string `json:"jump_name,omitempty"`
	JumpStep  int    `json:"jump_step,omitempty"`
	JumpSteps int    `json:"jump_steps,omitempty"`
}

func promptJump(h sshlayer.PromptHop) PromptJump {
	return PromptJump{JumpName: h.Name, JumpStep: h.Step, JumpSteps: h.Steps}
}

// AuthPromptQuestion is one server-issued challenge line.
type AuthPromptQuestion struct {
	Echo bool   `json:"echo"`
	Text string `json:"text"`
}

// AuthPromptEvent asks the frontend to answer a server's keyboard-interactive
// (or plain password) challenge.
type AuthPromptEvent struct {
	PromptID    string               `json:"prompt_id"`
	Label       string               `json:"label"`
	Host        string               `json:"host"`
	Port        int                  `json:"port"`
	User        string               `json:"user"`        // account being authenticated
	Name        string               `json:"name"`        // server-provided title
	Instruction string               `json:"instruction"` // server-provided instruction
	Questions   []AuthPromptQuestion `json:"questions"`
	// SaveFor names the connection or inventory host being connected when
	// the challenge is a single password question and the target has no
	// stored password: the prompt then offers to save it (an extra answer
	// "save" after the password), stored once the connect succeeds.
	SaveFor string `json:"save_for,omitempty"`
	// SaveLocked: saving needs the vault, which is locked.
	SaveLocked bool `json:"save_locked,omitempty"`
	// CanSwitchUser: the username can be edited next to the password
	// (answers[2]); another one signs in as that user instead.
	CanSwitchUser bool `json:"can_switch_user,omitempty"`
	// What was tried before asking and refused: a credential's key (its id
	// and name), a saved password. ConnectionID is the saved connection it is
	// about, "" for others; the window reads there where the values are set.
	RefusedKeyID    string `json:"refused_key_id,omitempty"`
	RefusedKey      string `json:"refused_key,omitempty"`
	RefusedPassword bool   `json:"refused_password,omitempty"`
	ConnectionID    string `json:"connection_id,omitempty"`
	PromptJump
}

// initAuthPrompts wires the ssh-layer hooks to the IPC-backed implementations.
func (a *App) initAuthPrompts() {
	sshlayer.UsernamePromptHook = a.promptUsername
	sshlayer.InteractiveAuthHook = a.promptInteractiveAuth
	sshlayer.TOTPSecretHook = a.externalTOTPSecret
}

// registerPrompt allocates a pending-prompt channel and returns its id.
func (a *App) registerPrompt() (string, chan authPromptReply) {
	id := uuid.New().String()
	ch := make(chan authPromptReply, 1)
	a.pendingAuthPromptsMu.Lock()
	a.pendingAuthPrompts[id] = ch
	a.pendingAuthPromptsMu.Unlock()
	return id, ch
}

func (a *App) unregisterPrompt(id string) {
	a.pendingAuthPromptsMu.Lock()
	delete(a.pendingAuthPrompts, id)
	a.pendingAuthPromptsMu.Unlock()
}

var errPromptCancelled = errors.New("cancelled by user")

// waitPrompt blocks for the frontend reply, the app shutting down, the
// connect attempt being cancelled (ctx), or the timeout. All but the first
// abort the connect; a prompt given up on is taken off the screen.
func (a *App) waitPrompt(ctx context.Context, id string, ch chan authPromptReply) (authPromptReply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case r := <-ch:
		if r.cancelled {
			return r, errPromptCancelled
		}
		return r, nil
	case <-a.ctx.Done():
		return authPromptReply{}, fmt.Errorf("app is shutting down")
	case <-ctx.Done():
		EventsEmit("auth_prompt_gone", map[string]string{"prompt_id": id})
		return authPromptReply{}, ctx.Err()
	case <-time.After(promptTimeout):
		log.Printf("auth prompt %s timed out after %s; aborting", id, promptTimeout)
		EventsEmit("auth_prompt_gone", map[string]string{"prompt_id": id})
		return authPromptReply{}, fmt.Errorf("prompt timed out")
	}
}

// promptUsername backs sshlayer.UsernamePromptHook.
func (a *App) promptUsername(ctx context.Context, hop sshlayer.PromptHop) (sshlayer.PromptReply, error) {
	id, ch := a.registerPrompt()
	defer a.unregisterPrompt(id)

	var none sshlayer.PromptReply
	ev := UsernamePromptEvent{PromptID: id, Label: hop.Label, Host: hop.Host, Port: hop.Port, PromptJump: promptJump(hop)}
	// A jump host is never the connect's target, even at the same address.
	var t *promptTarget
	switch {
	case hop.Step > 0:
		if hop.ConnectionID != "" {
			ev.RememberFor, ev.RememberOff = hop.Name, true
		}
	default:
		if t = promptTargetFor(hop.Host); t != nil && (t.dyn != nil || t.connID != "") {
			ev.RememberFor, ev.RememberOff = t.name, t.dyn == nil
		}
	}
	EventsEmit("username_prompt", ev)
	a.RequestAttention()

	r, err := a.waitPrompt(ctx, id, ch)
	if err != nil {
		return none, err
	}
	if len(r.answers) == 0 {
		return none, fmt.Errorf("no username provided")
	}
	out := sshlayer.PromptReply{User: strings.TrimSpace(r.answers[0])}
	if ev.RememberFor != "" && len(r.answers) > 1 && r.answers[1] == "remember" {
		if t != nil {
			rememberPromptUser(t, out.User)
		} else {
			out.Commit = func() { a.saveTypedLogin(hop.ConnectionID, hop.Host, hop.Port, out.User, "") }
		}
	}
	return out, nil
}

// promptInteractiveAuth backs sshlayer.InteractiveAuthHook.
func (a *App) promptInteractiveAuth(ctx context.Context, hop sshlayer.PromptHop, name, instruction string, prompts []sshlayer.InteractiveAuthPrompt) (sshlayer.PromptReply, error) {
	var none sshlayer.PromptReply
	id, ch := a.registerPrompt()
	defer a.unregisterPrompt(id)

	qs := make([]AuthPromptQuestion, len(prompts))
	for i, p := range prompts {
		qs[i] = AuthPromptQuestion{Echo: p.Echo, Text: p.Text}
	}
	ev := AuthPromptEvent{
		PromptID: id, Label: hop.Label, Host: hop.Host, Port: hop.Port, User: hop.User,
		Name: name, Instruction: instruction, Questions: qs, PromptJump: promptJump(hop),
	}
	jump := hop.Step > 0
	ev.CanSwitchUser = hop.CanSwitchUser && isPasswordChallenge(prompts)
	var t *promptTarget
	offer := false
	if jump {
		// Kept on the bastion's own connection, when it has no password yet.
		offer = hop.ConnectionID != "" && isPasswordChallenge(prompts) && !a.GetConnectionHasPassword(hop.ConnectionID)
		ev.SaveFor = hop.Name
	} else if t = promptTargetFor(hop.Host); t != nil && t.offerSave && isPasswordChallenge(prompts) {
		offer = true
		ev.SaveFor = t.name
	}
	ev.RefusedPassword, ev.ConnectionID = hop.PasswordRefused, hop.ConnectionID
	if !jump && t != nil {
		ev.ConnectionID = t.connID
	}
	if hop.KeyRefused {
		if c, err := a.db.GetCredential(hop.CredentialID); err == nil && c != nil {
			ev.RefusedKeyID, ev.RefusedKey = c.ID, c.Name
		}
	}
	if !offer {
		ev.SaveFor = ""
	} else {
		ev.SaveLocked = a.vault.Status().Kind != creds.StatusUnlocked
	}
	EventsEmit("auth_prompt", ev)
	a.RequestAttention()

	r, err := a.waitPrompt(ctx, id, ch)
	if err != nil {
		return none, err
	}
	answers := r.answers
	var out sshlayer.PromptReply
	if ev.CanSwitchUser && len(answers) > 2 {
		if u := strings.TrimSpace(answers[2]); u != "" && u != hop.User {
			out.User = u
		}
	}
	save := offer && !ev.SaveLocked && len(r.answers) > 1 && r.answers[1] == "save"
	if len(answers) > len(prompts) {
		answers = answers[:len(prompts)]
	}
	out.Answers = answers
	// The username to keep with a saved password: one that replaces the
	// configured one, typed now or at an earlier round.
	user := out.User
	if user == "" && hop.Switched {
		user = hop.User
	}
	if jump {
		switch {
		case save && len(answers) == 1:
			// With the account it belongs to, also one the hop took from the
			// target: another host behind this bastion may bring another.
			as := user
			if as == "" {
				as = hop.User
			}
			out.Commit = func() { a.saveTypedLogin(hop.ConnectionID, hop.Host, hop.Port, as, answers[0]) }
		case mentionsPassword(prompts):
			// Asked again: the password ticked before did not log in.
			out.Commit = func() {}
		}
		return out, nil
	}
	if mentionsPassword(prompts) {
		// Every round asking for a password again (with a code, say)
		// means the one noted before was not the one that logged in; a
		// ticked answer below notes the new one. Without one target to
		// tell, every connect to this host drops its noted password:
		// saving none is safe, a stale one is not.
		clearPromptPasswords(hop.Host)
	}
	if t != nil && user != "" {
		// Another account now: kept only with this login, and a username
		// remembered before it is not the one that signs in.
		keep := ""
		if save {
			keep = user
		}
		rememberPromptUser(t, keep)
	}
	if offer && !ev.SaveLocked && len(answers) == 1 {
		// The last password typed for the target is what logged in (or
		// nothing is stored at all); an unticked answer drops an earlier
		// ticked one.
		pass := ""
		if save {
			pass = answers[0]
		}
		savePromptPassword(t, pass)
	}
	return out, nil
}

// typedLoginMu keeps two saves from mixing one's username with the other's
// password.
var typedLoginMu sync.Mutex

// saveTypedLogin keeps a login typed at a prompt on a saved connection: the
// password in the vault, the username as the connection's own setting (My
// settings on a catalog connection). Empty values are left alone. host and
// port are where the login worked: the connection may have been edited while the
// prompt was open, and a login is not kept for another address, nor over a
// password set meanwhile. A failure is reported and does not touch the
// connect that just worked.
func (a *App) saveTypedLogin(connectionID, host string, port int, user, pass string) {
	typedLoginMu.Lock()
	defer typedLoginMu.Unlock()
	fail := func(name string, err error) {
		log.Printf("save login for %s: %v", connectionID, err)
		EventsEmit("connection_login_save_failed", map[string]string{"name": name, "error": err.Error()})
	}
	c, err := a.db.GetConnection(connectionID)
	if err != nil {
		fail("the connection", err)
		return
	}
	rs, err := resolver.ResolveConnection(a.db, connectionID)
	if err != nil {
		fail(c.Name, err)
		return
	}
	if c.CatalogState == "removed" {
		fail(c.Name, errors.New("it left its catalog; keep it as a local connection first"))
		return
	}
	if !strings.EqualFold(strings.TrimSpace(rs.Hostname), strings.TrimSpace(host)) || int(rs.Port) != port {
		fail(c.Name, errors.New("its address changed while you were signing in"))
		return
	}
	if pass != "" && c.PasswordVaultKey != nil {
		fail(c.Name, errors.New("it got a password of its own meanwhile"))
		return
	}
	// The password first: a username kept without it would be half a login.
	if pass != "" {
		if err := a.SetConnectionPassword(connectionID, pass); err != nil {
			fail(c.Name, err)
			return
		}
		a.recordAudit("connection.password.save", connectionID, map[string]string{"name": c.Name})
	}
	if user != "" && (rs.Username == nil || *rs.Username != user) {
		ov := c.Overrides
		ov.Username = &user
		if _, err := a.updateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
			if pass != "" { // it had none before
				if cerr := a.ClearConnectionPassword(connectionID); cerr != nil {
					log.Printf("save login for %s: drop its password again: %v", connectionID, cerr)
				}
			}
			fail(c.Name, fmt.Errorf("username: %w", err))
			return
		}
		a.recordAudit("connection.username.save", connectionID, map[string]string{"name": c.Name})
	}
	EventsEmit("connection_login_saved", map[string]string{"connection_id": connectionID})
}

// isPasswordChallenge reports whether a challenge asks only for a
// password: one hidden question that names it. A verification code, an
// OTP or anything else is never offered for saving (a one-time code
// stored as a password would only fail the next login).
func isPasswordChallenge(prompts []sshlayer.InteractiveAuthPrompt) bool {
	return len(prompts) == 1 && asksPassword(prompts)
}

// oneTimeWords marks a question for a one-time secret, as whole words
// ("Password (typing hidden):" is not a PIN).
var oneTimeWords = regexp.MustCompile(`\b(one[- ]time|[th]?otp|token|verification|code|pin)\b`)

// oneTimePassword is the phrase of a one-time password ("One-time
// password:", "TOTP password:"), the second factor after the password; a
// question whose only "password" is in it does not ask for the password.
var oneTimePassword = regexp.MustCompile(`\b(one[- ]time|[th]?otp)[\s-]+password`)

// mentionsPassword reports whether any hidden question of a challenge asks
// for the password again, a combined one included ("Password and
// verification code:"): such a later round means a password noted for
// saving before was not the one that logged in. A one-time password alone
// is the second factor after it and keeps the noted one.
func mentionsPassword(prompts []sshlayer.InteractiveAuthPrompt) bool {
	for _, p := range prompts {
		t := strings.ToLower(p.Text)
		if !p.Echo && strings.Contains(oneTimePassword.ReplaceAllString(t, ""), "password") {
			return true
		}
	}
	return false
}

// asksPassword reports whether a challenge has a hidden question for a
// reusable password, not a one-time one ("One-time password:", "OTP
// password", a token or verification code).
func asksPassword(prompts []sshlayer.InteractiveAuthPrompt) bool {
	for _, p := range prompts {
		if p.Echo {
			continue
		}
		t := strings.ToLower(p.Text)
		if strings.Contains(t, "password") && !oneTimeWords.MatchString(t) {
			return true
		}
	}
	return false
}

// SshRespondAuthPrompt is called by the frontend to answer a username or
// keyboard-interactive prompt. cancel=true (or a nil answers slice on cancel)
// aborts the connect.
func (a *App) SshRespondAuthPrompt(promptID string, answers []string, cancel bool) error {
	a.pendingAuthPromptsMu.Lock()
	ch, ok := a.pendingAuthPrompts[promptID]
	a.pendingAuthPromptsMu.Unlock()
	if !ok {
		return fmt.Errorf("unknown prompt %s", promptID)
	}
	// The first reply counts; a second one (double click, cancel right
	// after submit, a reply racing the timeout) must not block on the full
	// one-slot channel for good.
	select {
	case ch <- authPromptReply{answers: answers, cancelled: cancel}:
		return nil
	default:
		return fmt.Errorf("prompt %s already answered", promptID)
	}
}
