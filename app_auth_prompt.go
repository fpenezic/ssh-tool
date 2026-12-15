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
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	sshlayer "ssh-tool/internal/ssh"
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
			return r, fmt.Errorf("cancelled by user")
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
func (a *App) promptUsername(ctx context.Context, label, host string, port int) (string, error) {
	id, ch := a.registerPrompt()
	defer a.unregisterPrompt(id)

	ev := UsernamePromptEvent{PromptID: id, Label: label, Host: host, Port: port}
	t := promptTargetFor(host)
	if t != nil && t.dyn != nil {
		ev.RememberFor = t.name
	}
	EventsEmit("username_prompt", ev)
	a.RequestAttention()

	r, err := a.waitPrompt(ctx, id, ch)
	if err != nil {
		return "", err
	}
	if len(r.answers) == 0 {
		return "", fmt.Errorf("no username provided")
	}
	if t != nil && t.dyn != nil && len(r.answers) > 1 && r.answers[1] == "remember" {
		rememberPromptUser(t, strings.TrimSpace(r.answers[0]))
	}
	return r.answers[0], nil
}

// promptInteractiveAuth backs sshlayer.InteractiveAuthHook.
func (a *App) promptInteractiveAuth(label, host string, port int, user, name, instruction string, prompts []sshlayer.InteractiveAuthPrompt) ([]string, error) {
	id, ch := a.registerPrompt()
	defer a.unregisterPrompt(id)

	qs := make([]AuthPromptQuestion, len(prompts))
	for i, p := range prompts {
		qs[i] = AuthPromptQuestion{Echo: p.Echo, Text: p.Text}
	}
	ev := AuthPromptEvent{
		PromptID: id, Label: label, Host: host, Port: port, User: user,
		Name: name, Instruction: instruction, Questions: qs,
	}
	t := promptTargetFor(host)
	offer := t != nil && t.offerSave && isPasswordChallenge(prompts)
	if offer {
		ev.SaveFor = t.name
		ev.SaveLocked = a.vault.Status().Kind != creds.StatusUnlocked
	}
	EventsEmit("auth_prompt", ev)
	a.RequestAttention()

	// Asked inside the SSH handshake, which has no context to hand down.
	r, err := a.waitPrompt(context.Background(), id, ch)
	if err != nil {
		return nil, err
	}
	answers := r.answers
	if len(answers) > len(prompts) {
		answers = answers[:len(prompts)]
	}
	if mentionsPassword(prompts) {
		// Every round asking for a password again (with a code, say)
		// means the one noted before was not the one that logged in; a
		// ticked answer below notes the new one. Without one target to
		// tell, every connect to this host drops its noted password:
		// saving none is safe, a stale one is not.
		clearPromptPasswords(host)
	}
	if offer && !ev.SaveLocked && len(answers) == 1 {
		// The last password typed for the target is what logged in (or
		// nothing is stored at all); an unticked answer drops an earlier
		// ticked one.
		pass := ""
		if len(r.answers) > 1 && r.answers[1] == "save" {
			pass = answers[0]
		}
		savePromptPassword(t, pass)
	}
	return answers, nil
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
