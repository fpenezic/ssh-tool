package main

// sudo in a command the LLM runs, where the login's sudo asks for a password
// ("LLM may use sudo" on the connection or its folder). The app answers with
// the saved password; the LLM never gets it. See internal/ssh/runsudo.go.

import (
	"context"
	"errors"
	"log"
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

// rememberSudo holds for as long as the session is shared: a reconnect is
// another session, and asks again.
func (a *App) rememberSudo(sessionID string) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.mcp.grants[sessionID] != mcpGrantNone {
		a.mcp.sudoOK[sessionID] = true
	}
}

func (a *App) forgetSudo(sessionID string) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	delete(a.mcp.sudoOK, sessionID)
}

// llmSudoPassword is what the login's sudo asks for: the Become password when
// one is chosen for sudo, else the connection's own. "" when none is saved.
func (a *App) llmSudoPassword(ctx context.Context, sessionID string) (string, error) {
	s := a.sessionSettings(sessionID)
	if s == nil || !s.LlmSudo {
		return "", errors.New("the connection's settings changed meanwhile; the command was not run")
	}
	if s.BecomeMethod == "sudo" && s.BecomeAuthRef != nil {
		p, err := a.credentialPassword(askedNow(ctx), *s.BecomeAuthRef)
		if err != nil {
			// No detail: the error can name the credential's store.
			log.Printf("llm sudo: the chosen credential gave no password (session %s)", sessionID)
		}
		return p, nil
	}
	return a.resolveSudoCandidate(sessionID), nil
}

// runWithSudo runs command with sudo opened by the saved password; gave says
// that the password was handed over.
func (a *App) runWithSudo(ctx context.Context, sessionID string, client *ssh.Client, command string) (out string, gave bool, err error) {
	pw, err := a.llmSudoPassword(ctx, sessionID)
	if err != nil {
		return "", false, err
	}
	// The vault or a password manager may have asked the user to unlock it.
	if err := a.mcpStillAllowed(sessionID); err != nil {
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
func sudoAdvice(command, out string, on, gave bool) string {
	switch {
	case !sshlayer.UsesSudo(command) || !sshlayer.SudoNoTicket(out):
		return ""
	case gave:
		return "\n[ssh-tool: part of the command called sudo from a subshell or a script, where sudo asks again. " +
			"Put all of it into one call: sudo sh -c '...'. What came before may already have run.]"
	case on:
		return "\n[ssh-tool: sudo asks for a password on this host and the app has none saved for this connection. " +
			"The user can save one, or you put the command at their prompt with type_into_terminal.]"
	}
	return "\n[ssh-tool: sudo asks for a password on this host, and a command run here cannot answer. " +
		"The user can turn on \"LLM may use sudo\" on the connection, or you put the command at their prompt with type_into_terminal.]"
}
