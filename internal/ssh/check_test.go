package ssh

import (
	"context"
	"errors"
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
