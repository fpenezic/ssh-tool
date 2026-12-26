package ssh

import (
	"errors"
	"strings"

	"ssh-tool/internal/store"
)

// loginRefused is a handshake that ended because the server took none of the
// logins offered. It reads as the error it wraps.
type loginRefused struct {
	error
	hop PromptHop // with what was refused
}

func (e *loginRefused) Unwrap() error { return e.error }

// refusedLogin marks err as a refused login, when it is one.
func refusedLogin(err error, l *hopLogin, user string, m *AuthMaterial, password bool) error {
	_, tried, ok := strings.Cut(err.Error(), "unable to authenticate, attempted methods [")
	if !ok {
		// A server that asks its question again after a wrong answer ends as
		// "nobody can answer", when no other method is left.
		if !strings.Contains(err.Error(), "and nobody can answer") {
			return err
		}
		l.mu.Lock()
		again := !l.unanswered
		l.mu.Unlock()
		if !again {
			return err
		}
		tried = "keyboard-interactive]"
	}
	tried, _, _ = strings.Cut(tried, "]")
	hop := l.hop
	hop.User = user
	password = password || m != nil && m.Password != ""
	l.mu.Lock()
	defer l.mu.Unlock()
	hop.CredentialID = l.credentialID
	for _, t := range strings.Fields(tried) {
		switch t {
		case "publickey":
			// Also listed when there was no key to send (an empty agent).
			hop.KeyRefused = l.keysSent
		case "password":
			hop.PasswordRefused = password
		case "keyboard-interactive":
			// It may have asked for a code only, or for one next to the
			// password: then nobody can tell which of the two was wrong.
			if f := l.fill; password && f != nil && f.pwUsed && !f.totpUsed {
				hop.PasswordRefused = true
			}
		}
	}
	return &loginRefused{err, hop}
}

// RefusedLogin is what a run that asks nobody tried at a server that did
// not let it in: the same fields the password prompt gets, for the same sentence.
type RefusedLogin struct {
	User string `json:"user"`
	// ConnectionID is the connection the login belongs to, a jump host's own
	// one when that refused it; Jump is then its name.
	ConnectionID    string `json:"connection_id,omitempty"`
	Jump            string `json:"jump,omitempty"`
	RefusedKeyID    string `json:"refused_key_id,omitempty"`
	RefusedKey      string `json:"refused_key,omitempty"`
	RefusedPassword bool   `json:"refused_password,omitempty"`
}

// refusedOf reads a refused login out of a connect error, nil when it failed
// for another reason. connectionID is the connection that was dialled.
func refusedOf(db *store.DB, err error, connectionID string) *RefusedLogin {
	var e *loginRefused
	if !errors.As(err, &e) {
		return nil
	}
	out := &RefusedLogin{User: e.hop.User, ConnectionID: connectionID, RefusedPassword: e.hop.PasswordRefused}
	if e.hop.Step > 0 {
		out.ConnectionID, out.Jump = e.hop.ConnectionID, e.hop.Name
		if out.Jump == "" {
			out.Jump = e.hop.Host
		}
	}
	if e.hop.KeyRefused && e.hop.CredentialID != "" {
		if c, err := db.GetCredential(e.hop.CredentialID); err == nil && c != nil {
			out.RefusedKeyID, out.RefusedKey = c.ID, c.Name
		}
	}
	return out
}
