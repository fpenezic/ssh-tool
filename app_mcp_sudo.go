package main

// sudo in a command the LLM runs, where the login's sudo asks for a password
// ("LLM may use sudo" on the connection or its folder). The app answers with
// the saved password; the LLM never gets it. See internal/ssh/runsudo.go.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// sessionSettings are the settings of the session's connection as they are
// now, nil when it leads elsewhere by now: what is saved on it, the switch and
// the password, is then about another server.
func (a *App) sessionSettings(sessionID string) *store.ResolvedSettings {
	a.metaMu.Lock()
	meta := a.sessionMeta[sessionID]
	a.metaMu.Unlock()
	if meta.connectionID == "" || meta.endpoint == "" {
		return nil
	}
	s, err := a.resolveAnyConnection(meta.connectionID)
	if err != nil {
		return nil
	}
	a.fillUsername(s)
	if !sameLogin(meta.endpoint, sessionEndpoint(s)) {
		return nil
	}
	return s
}

// sweepSudo forgets what was remembered for sessions whose switch is off by
// now: turned on again, it asks again.
func (a *App) sweepSudo() {
	a.mcp.mu.Lock()
	ids := slices.Collect(maps.Keys(a.mcp.sudoOK))
	a.mcp.mu.Unlock()
	for _, id := range ids {
		if !a.llmSudoOn(id) {
			a.forgetSudo(id)
		}
	}
}

func (a *App) llmSudoOn(sessionID string) bool {
	s := a.sessionSettings(sessionID)
	return s != nil && s.LlmSudo
}

func (a *App) sudoRemembered(sessionID string) bool {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	return a.mcp.sudoOK[sessionID]
}

// rememberSudo holds for as long as the session is auto-run: a reconnect is
// another session, and asks again. share is the shareNo the question was asked
// under: shared anew since, it is not about this share.
func (a *App) rememberSudo(sessionID string, share int) {
	if !a.llmSudoOn(sessionID) {
		return
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.mcp.grants[sessionID] == mcpGrantReadRunYolo && a.mcp.shareNo[sessionID] == share {
		a.mcp.sudoOK[sessionID] = true
	}
}

func (a *App) shareNo(sessionID string) int {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	return a.mcp.shareNo[sessionID]
}

func (a *App) forgetSudo(sessionID string) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	delete(a.mcp.sudoOK, sessionID)
}

// sudoSource is where the password for the login's sudo is saved: the
// credential ref (the Become password when one is chosen for sudo), or with
// own the connection itself. Neither: none is saved, or, with no user set, it
// is not known whose it is.
func (a *App) sudoSource(sessionID string, s *store.ResolvedSettings) (connID string, own bool, ref *string) {
	a.metaMu.Lock()
	id := a.sessionMeta[sessionID].connectionID
	a.metaMu.Unlock()
	switch {
	case s.BecomeMethod == "sudo" && s.BecomeAuthRef != nil:
		return id, false, s.BecomeAuthRef
	case s.Username == nil || *s.Username == "":
		return id, false, nil
	case a.savedLoginAccount(id) != "":
		return id, true, nil
	case s.AuthRef == nil:
		return id, false, nil
	}
	if c, err := a.db.GetCredential(*s.AuthRef); err == nil && c.Kind != store.CredPassword {
		return id, false, nil // a key
	}
	return id, false, s.AuthRef
}

// savesSudoPassword reports whether the switch is on and there is a password
// for it, readable or not. It unlocks nothing.
func (a *App) savesSudoPassword(sessionID string) bool {
	s := a.sessionSettings(sessionID)
	if s == nil || !s.LlmSudo {
		return false
	}
	_, own, ref := a.sudoSource(sessionID, s)
	return own || ref != nil
}

// llmSudoPassword is what the login's sudo asks for, "" when none is saved.
func (a *App) llmSudoPassword(ctx context.Context, sessionID string) (p string, err error) {
	s := a.sessionSettings(sessionID)
	if s == nil {
		return "", errSudoChanged
	}
	switch id, own, ref := a.sudoSource(sessionID, s); {
	case own:
		p = a.savedLoginPassword(id)
	case ref != nil:
		p, err = a.credentialPassword(askedNow(ctx), *ref)
	default:
		return "", nil
	}
	if err != nil || p == "" {
		return "", errSudoPasswordKept
	}
	return p, nil
}

// sudoStillAllowed looks again at everything the user may have changed while
// the server, the vault or a password manager was waited for.
func (a *App) sudoStillAllowed(sessionID string, approved bool) error {
	if !a.llmSudoOn(sessionID) {
		a.forgetSudo(sessionID)
		return errSudoChanged
	}
	lvl := a.grantLevel(sessionID)
	if !canRun(lvl) {
		return errAccessTaken
	}
	if !approved && (lvl != mcpGrantReadRunYolo || !a.sudoRemembered(sessionID)) {
		return errors.New("the user wants to be asked again; nothing was run. Call it again to ask")
	}
	return nil
}

var errSudoChanged = errors.New("the connection's settings changed meanwhile; the command was not run")

// errSudoPasswordKept: there is a password, but it could not be read (the vault
// or its store is locked, or the user cancelled). No detail for the LLM: the
// error can name the store.
var errSudoPasswordKept = errors.New("the password saved for sudo could not be read; the command was not run")

// runWithSudo runs command with sudo opened by the saved password; gave says
// that the password was handed over. approved: the user said yes to this very
// command, not to the session.
func (a *App) runWithSudo(ctx context.Context, sessionID string, client *ssh.Client, command string, approved bool) (out string, gave bool, err error) {
	pw, err := a.llmSudoPassword(ctx, sessionID)
	if err != nil {
		return "", false, err
	}
	turn := func() error { return a.sudoStillAllowed(sessionID, approved) }
	if pw == "" {
		// Taken off meanwhile. This very command may be one that sudo lets the
		// login run without.
		if err := turn(); err != nil {
			return "", false, err
		}
		out, err = sshlayer.RunCapture(ctx, client, command)
		return out, false, err
	}
	a.metaMu.Lock()
	login := endpointLogin(a.sessionMeta[sessionID].endpoint)
	a.metaMu.Unlock()
	var given atomic.Bool
	out, err = sshlayer.RunCaptureSudo(ctx, client, command, sshlayer.SudoUse{
		Password: pw, Login: login, Turn: turn,
		Given: func() { given.Store(true) },
		// Each try counts against the account: the next one is the user's call.
		Refused: func() { a.forgetSudo(sessionID) },
	})
	return out, given.Load(), err
}

// sudoAdvice tells the LLM what to do about a sudo that found nobody to ask.
func (a *App) sudoAdvice(sessionID, command, out string, gave bool) string {
	switch {
	case !sshlayer.SudoNoTicket(out) || sshlayer.IsReadOnly(command, nil): // a log may say so too
		return ""
	case gave || a.llmSudoOn(sessionID) && !sshlayer.UsesSudo(command):
		return "\n[ssh-tool: part of the command called sudo from a subshell, a script or a program like timeout or xargs, where sudo asks again. " +
			"Put all of it into one call: sudo sh -c '...'. What came before may already have run.]"
	case a.llmSudoOn(sessionID):
		return "\n[ssh-tool: sudo asks for a password on this host and the app has none saved for this connection. " +
			"The user can save one, or you put the command at their prompt with type_into_terminal.]"
	}
	return "\n[ssh-tool: sudo asks for a password on this host, and a command run here cannot answer. " +
		"The user can turn on \"LLM may use sudo\" on the connection, or you put the command at their prompt with type_into_terminal.]"
}
