package ssh

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// Run command asks nobody: its result has to say who was refused, on the
// target as on a jump host.
func TestBatchExecSaysWhoWasRefused(t *testing.T) {
	prev := JumpPrefixHook
	t.Cleanup(func() { JumpPrefixHook = prev })
	JumpPrefixHook = nil
	srv := startLoginServerKI(t, "ops", "right", true)
	bastion := startLoginServer(t, "gate", "right")
	user, wrong := "root", "wrong"
	run := func(s *store.ResolvedSettings) BatchHostResult {
		return BatchExec(nil, nil, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second,
			[]BatchHostInput{{ConnectionID: "c1", Settings: s, Name: "web3"}}, "true", 5)[0]
	}

	r := run(&store.ResolvedSettings{Hostname: srv.host, Port: srv.port, Username: &user, PasswordOverride: &wrong})
	if r.Refused == nil || *r.Refused != (RefusedLogin{User: "root", ConnectionID: "c1", RefusedPassword: true}) {
		t.Fatalf("target: %+v (%s)", r.Refused, r.Error)
	}
	if !strings.Contains(r.Error, "unable to authenticate") {
		t.Fatalf("the error itself changed: %s", r.Error)
	}

	r = run(&store.ResolvedSettings{Hostname: srv.host, Port: 1, Username: &user, PasswordOverride: &wrong})
	if r.Error == "" || r.Refused != nil {
		t.Fatalf("an unreachable server is no refused login: %+v (%s)", r.Refused, r.Error)
	}

	gate := "gate"
	r = run(&store.ResolvedSettings{Hostname: srv.host, Port: srv.port, Username: &user, PasswordOverride: &wrong,
		JumpHost: jumpSpec(bastion, "edge", &gate, nil)})
	if r.State != "error" || r.Refused != nil {
		t.Fatalf("a jump host with no login was not refused, it was not tried: %+v", r)
	}
}

func TestRefusedLoginNamesTheJumpHost(t *testing.T) {
	err := refusedLogin(errAuth("[none password]"), &hopLogin{hop: PromptHop{Step: 1, Steps: 1, Name: "edge", ConnectionID: "b1"}}, "gate", nil, true)
	got := refusedOf(nil, err, "c1")
	if got == nil || *got != (RefusedLogin{User: "gate", ConnectionID: "b1", Jump: "edge", RefusedPassword: true}) {
		t.Fatalf("%+v", got)
	}
	// A code alone, or next to the password, is not the password; a key that
	// was never sent (an empty agent) was not refused.
	for tried, fill := range map[string]*kiAutofill{
		"[none keyboard-interactive]":  {totpUsed: true},
		"[none keyboard-interactive] ": {pwUsed: true, totpUsed: true},
		"[none publickey]":             nil,
	} {
		got := refusedOf(nil, refusedLogin(errAuth(tried), &hopLogin{credentialID: "k", fill: fill}, "ops", nil, true), "c1")
		if got.RefusedPassword || got.RefusedKey != "" {
			t.Errorf("%s: %+v", tried, got)
		}
	}
	if refusedOf(nil, errAuth("x"), "c1") != nil {
		t.Fatal("an unmarked error is no refused login")
	}
}

type errAuth string

func (e errAuth) Error() string {
	return "ssh: unable to authenticate, attempted methods " + string(e) + ", no supported methods remain"
}

// The server takes only questions of its own and asks again after a wrong
// answer.
func TestRefusedPasswordAskedAgain(t *testing.T) {
	err := errors.New(`server asked "Password: " and nobody can answer`)
	fill := &kiAutofill{pwUsed: true}
	if got := refusedOf(nil, refusedLogin(err, &hopLogin{fill: fill}, "ops", nil, true), "c1"); got == nil || !got.RefusedPassword {
		t.Fatalf("%+v", got)
	}
	if got := refusedOf(nil, refusedLogin(err, &hopLogin{fill: fill, unanswered: true}, "ops", nil, true), "c1"); got != nil {
		t.Fatalf("a question nothing is saved for: %+v", got)
	}
}

// Every host that was dialed reports to Done, one that was refused or has no
// settings does not.
func TestBatchExecDone(t *testing.T) {
	prev := JumpPrefixHook
	t.Cleanup(func() { JumpPrefixHook = prev })
	JumpPrefixHook = nil
	srv := startLoginServer(t, "ops", "right")
	user, wrong := "ops", "wrong"
	s := &store.ResolvedSettings{Hostname: srv.host, Port: srv.port, Username: &user, PasswordOverride: &wrong}
	got := make(chan BatchHostResult, 3)
	done := func(r BatchHostResult) { got <- r }
	BatchExec(nil, nil, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, []BatchHostInput{
		{ConnectionID: "dialed", Settings: s, Done: done},
		{ConnectionID: "disabled", Settings: s, Refused: "disabled", Done: done},
		{ConnectionID: "unresolved", Done: done},
	}, "true", 5)
	close(got)
	var ids []string
	for r := range got {
		ids = append(ids, r.ConnectionID)
		if r.Error == "" {
			t.Errorf("no result: %+v", r)
		}
	}
	if len(ids) != 1 || ids[0] != "dialed" {
		t.Fatalf("reported: %v", ids)
	}
}
