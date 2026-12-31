package main

// sudo in a command the LLM runs, where the login's sudo asks for a password
// ("LLM may use sudo" on the connection or its folder). The app answers with
// the saved password; the LLM never gets it. See internal/ssh/runsudo.go.

import (
	"context"
	"errors"
	"maps"
	"slices"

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
	if err != nil || !sameLogin(meta.endpoint, sessionEndpoint(s)) {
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
// another session, and asks again.
func (a *App) rememberSudo(sessionID string) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.mcp.grants[sessionID] == mcpGrantReadRunYolo {
		a.mcp.sudoOK[sessionID] = true
	}
}

func (a *App) forgetSudo(sessionID string) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	delete(a.mcp.sudoOK, sessionID)
}

// llmSudoPassword is what the login's sudo asks for: the Become password when
// one is chosen for sudo, else the one saved for the connection, else its
// credential's. "" when there is none.
func (a *App) llmSudoPassword(ctx context.Context, sessionID string) (string, error) {
	s := a.sessionSettings(sessionID)
	if s == nil {
		return "", errSudoChanged
	}
	a.metaMu.Lock()
	id := a.sessionMeta[sessionID].connectionID
	a.metaMu.Unlock()
	ref := s.AuthRef
	if s.BecomeMethod == "sudo" && s.BecomeAuthRef != nil {
		ref = s.BecomeAuthRef
	} else if a.savedLoginAccount(id) != "" {
		if p := a.savedLoginPassword(id); p != "" {
			return p, nil
		}
		return "", errSudoPasswordKept
	} else if ref == nil {
		return "", nil
	} else if c, err := a.db.GetCredential(*ref); err == nil && c.Kind != store.CredPassword {
		return "", nil // a key
	}
	if p, err := a.credentialPassword(askedNow(ctx), *ref); err == nil && p != "" {
		return p, nil
	}
	return "", errSudoPasswordKept
}

// sudoStillAllowed looks again at everything the user may have changed while
// the server, the vault or a password manager was waited for.
func (a *App) sudoStillAllowed(sessionID string, approved bool) error {
	if !a.llmSudoOn(sessionID) {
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
	if err := a.sudoStillAllowed(sessionID, approved); err != nil {
		return "", false, err
	}
	if pw == "" {
		// This very command may be one that sudo lets the login run without.
		out, err = sshlayer.RunCapture(ctx, client, command)
		return out, false, err
	}
	out, err = sshlayer.RunCaptureSudo(ctx, client, command, pw)
	if errors.Is(err, sshlayer.ErrSudoRefused) {
		// Each try counts against the account: the next one is the user's call.
		a.forgetSudo(sessionID)
	}
	return out, true, err
}

// sudoAdvice tells the LLM what to do about a sudo that found nobody to ask.
func (a *App) sudoAdvice(sessionID, command, out string, gave bool) string {
	switch {
	case !sshlayer.SudoNoTicket(out) || sshlayer.IsReadOnly(command, nil): // a log may say so too
		return ""
	case gave || a.llmSudoOn(sessionID) && !sshlayer.UsesSudo(command):
		return "\n[ssh-tool: part of the command called sudo from a subshell or a script, where sudo asks again. " +
			"Put all of it into one call: sudo sh -c '...'. What came before may already have run.]"
	case a.llmSudoOn(sessionID):
		return "\n[ssh-tool: sudo asks for a password on this host and the app has none saved for this connection. " +
			"The user can save one, or you put the command at their prompt with type_into_terminal.]"
	}
	return "\n[ssh-tool: sudo asks for a password on this host, and a command run here cannot answer. " +
		"The user can turn on \"LLM may use sudo\" on the connection, or you put the command at their prompt with type_into_terminal.]"
}
