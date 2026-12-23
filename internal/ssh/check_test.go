package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

func runCheck(t *testing.T, s *store.ResolvedSettings) (string, error) {
	t.Helper()
	var got []string
	ctx := WithCheck(context.Background(), func(ev CheckEvent) { got = append(got, strconv.Itoa(ev.Hop)+ev.Phase) })
	sess, err := Connect(ctx, nil, nil, s, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil)
	if sess != nil {
		sess.Disconnect()
	}
	return strings.Join(got, " "), err
}

// A check uses what is saved and nothing else: no prompt, no shared bastion.
func TestCheckReportsWhereItStops(t *testing.T) {
	sc := &script{reply: func(PromptHop, bool, int) PromptReply { return PromptReply{User: "x", Answers: []string{"x"}} }}
	sc.install(t)
	JumpPrefixHook = func(context.Context, *store.ResolvedSettings, JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		t.Error("a check went over the shared bastion")
		return nil, nil, "", nil
	}
	user, right, wrong := "u", "pw", "old"
	tg := startLoginServer(t, user, right)
	base := store.ResolvedSettings{Hostname: tg.host, Port: tg.port, TunnelOnly: true, Username: &user}

	s := base
	s.PasswordOverride = &right
	if got, err := runCheck(t, &s); err != nil || got != "0start 0dialed 0reached 0ok" {
		t.Errorf("right password: %q %v", got, err)
	}
	s.PasswordOverride = &wrong
	if got, err := runCheck(t, &s); err == nil || errors.Is(err, ErrNoSavedLogin) || got != "0start 0dialed 0reached" {
		t.Errorf("wrong password: %q %v", got, err)
	}
	seen := len(tg.logins())
	s = base
	if got, err := runCheck(t, &s); !errors.Is(err, ErrNoSavedLogin) || got != "0start 0dialed 0reached" {
		t.Errorf("no login: %q %v", got, err)
	}
	// A bastion with nothing saved: reached, and the target is not tried.
	b := startLoginServer(t, "b", "b")
	s = base
	s.PasswordOverride, s.JumpHost = &right, jumpSpec(b, "b1", nil, nil)
	if got, err := runCheck(t, &s); !errors.Is(err, ErrNoSavedLogin) || got != "0start 0dialed 0reached" {
		t.Errorf("bastion without a login: %q %v", got, err)
	}
	if len(tg.logins()) != seen || len(b.logins()) != 0 {
		t.Errorf("a login was tried where none is saved: %v %v", tg.logins(), b.logins())
	}
	if len(sc.asked) != 0 {
		t.Errorf("asked %v", sc.asked)
	}
	// Nobody there.
	s = base
	s.Port, s.PasswordOverride = 1, &right
	if got, err := runCheck(t, &s); err == nil || errors.Is(err, ErrNoSavedLogin) || got != "0start 0dialed" {
		t.Errorf("closed port: %q %v", got, err)
	}
}

// A server that wants more than is saved is not a failed login; one that
// refuses what is saved is.
func TestCheckTellsMoreFromRefused(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hostKey, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	denied := errors.New("denied")
	pam := func(questions ...string) func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		return func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			for _, q := range questions {
				if a, err := ask("", "", []string{q}, []bool{false}); err != nil || a[0] != "pw" {
					return nil, denied
				}
			}
			return nil, nil
		}
	}
	password := func(next ssh.ServerAuthCallbacks) func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		return func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == "pw" {
				return nil, &ssh.PartialSuccessError{Next: next}
			}
			return nil, denied
		}
	}
	code := ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: pam("Verification code: ")}
	key := ssh.ServerAuthCallbacks{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, denied }}
	for name, c := range map[string]struct {
		cfg  ssh.ServerConfig
		pw   string
		more bool
	}{
		"password, then a code": {ssh.ServerConfig{PasswordCallback: password(code)}, "pw", true},
		"password, then a key":  {ssh.ServerConfig{PasswordCallback: password(key)}, "pw", true},
		"hangs up after the key": {ssh.ServerConfig{MaxAuthTries: 1, KeyboardInteractiveCallback: func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, denied }}}
		}}, "old", false},
		"wrong password":              {ssh.ServerConfig{PasswordCallback: password(code)}, "old", false},
		"one dialog, with a code":     {ssh.ServerConfig{KeyboardInteractiveCallback: pam("Password: ", "Verification code: ")}, "pw", true},
		"one dialog, wrong password":  {ssh.ServerConfig{KeyboardInteractiveCallback: pam("Password: ")}, "old", false},
		"asks the password once more": {ssh.ServerConfig{KeyboardInteractiveCallback: pam("Password: ", "Password: ")}, "pw", false},
	} {
		cfg := c.cfg
		cfg.AddHostKey(hostKey)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				nc, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { defer nc.Close(); _, _, _, _ = ssh.NewServerConn(nc, &cfg) }()
			}
		}()
		user := "u"
		_, err = runCheck(t, &store.ResolvedSettings{Hostname: "127.0.0.1", Port: uint16(ln.Addr().(*net.TCPAddr).Port), TunnelOnly: true, Username: &user, PasswordOverride: &c.pw})
		_ = ln.Close()
		if err == nil || errors.Is(err, ErrAsksMore) != c.more {
			t.Errorf("%s: %v, more should be %v", name, err, c.more)
		}
	}
}
