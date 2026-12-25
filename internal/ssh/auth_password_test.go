package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"

	"golang.org/x/crypto/ssh"
)

// handshakeWith runs a client handshake against an in-memory server that
// accepts only the password "right", returning the passwords it was offered.
func handshakeWith(t *testing.T, methods []ssh.AuthMethod) (bool, []string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	scfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			seen = append(seen, string(pw))
			if string(pw) == "right" {
				return nil, nil
			}
			return nil, errNoMorePasswords
		},
	}
	scfg.AddHostKey(signer)
	// Loopback TCP, not net.Pipe: the unbuffered pipe deadlocks the
	// simultaneous version exchange.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c2, err := ln.Accept()
		if err != nil {
			return
		}
		defer c2.Close()
		if sc, _, _, err := ssh.NewServerConn(c2, scfg); err == nil {
			sc.Close()
		}
	}()
	c1, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	ccfg := &ssh.ClientConfig{User: "u", Auth: methods, HostKeyCallback: ssh.InsecureIgnoreHostKey()}
	cc, _, _, err := ssh.NewClientConn(c1, "pipe", ccfg)
	ok := err == nil
	if ok {
		cc.Close()
	}
	c1.Close()
	<-done
	return ok, seen
}

// The bug this guards: a folder credential's password and the connection's
// own were two ssh.Password methods, and x/crypto skipped the second.
func TestTargetAuthTriesConnectionPasswordWithCredentialPassword(t *testing.T) {
	over := "right"
	ok, seen := handshakeWith(t, targetAuthMethods(&AuthMaterial{Password: "folder"}, &over, false, nil))
	if !ok {
		t.Fatalf("auth failed, server saw %v", seen)
	}
	if len(seen) != 1 || seen[0] != "right" {
		t.Errorf("connection password must go first, server saw %v", seen)
	}

	// Wrong connection password: the credential's is still tried.
	wrong := "stale"
	ok, seen = handshakeWith(t, targetAuthMethods(&AuthMaterial{Password: "right"}, &wrong, false, nil))
	if !ok || len(seen) != 2 {
		t.Errorf("fallback to credential password: ok=%v seen=%v", ok, seen)
	}
}

// A wrong stored password used to leave the password prompt dead.
func TestTargetAuthPromptsAfterWrongStoredPassword(t *testing.T) {
	old := InteractiveAuthHook
	defer func() { InteractiveAuthHook = old }()
	var hop PromptHop
	InteractiveAuthHook = func(_ context.Context, h PromptHop, _, _ string, _ []InteractiveAuthPrompt) (PromptReply, error) {
		hop = h
		return PromptReply{Answers: []string{"right"}}, nil
	}
	ok, seen := handshakeWith(t, targetAuthMethods(&AuthMaterial{Password: "wrong"}, nil, true, &hopLogin{}))
	if !ok || len(seen) != 2 || seen[1] != "right" {
		t.Errorf("prompt after a wrong stored password: ok=%v seen=%v", ok, seen)
	}
	if !hop.PasswordRefused || hop.KeyRefused {
		t.Errorf("the prompt does not know what was refused: %+v", hop)
	}
}

func TestPasswordSequenceDropsEmptyAndRepeats(t *testing.T) {
	if passwordSequence([]string{"", ""}, nil, nil) != nil {
		t.Error("no passwords must give no method")
	}
	ok, seen := handshakeWith(t, []ssh.AuthMethod{passwordSequence([]string{"x", "x", "", "right"}, nil, nil)})
	if !ok || len(seen) != 2 {
		t.Errorf("ok=%v seen=%v", ok, seen)
	}
}

func TestPromptKnowsTheRefusedKey(t *testing.T) {
	old := InteractiveAuthHook
	defer func() { InteractiveAuthHook = old }()
	var hop PromptHop
	InteractiveAuthHook = func(_ context.Context, h PromptHop, _, _ string, _ []InteractiveAuthPrompt) (PromptReply, error) {
		hop = h
		return PromptReply{Answers: []string{"x"}}, nil
	}
	for name, c := range map[string]struct {
		tried    []string
		keys     int
		switched bool
		want     bool
	}{
		"refused": {[]string{"none", "publickey"}, 1, false, true}, "not offered": {[]string{"none"}, 1, false, false}, "another user": {[]string{"publickey"}, 1, true, false},
		"an agent without keys": {[]string{"publickey"}, 0, false, false},
	} {
		l := &hopLogin{hop: PromptHop{Switched: c.switched}}
		m := &AuthMaterial{}
		l.offers("cred", m)
		m.keysOffered(c.keys)
		if _, err := l.nextMethod(&ssh.ClientAuthContext{TriedMethods: c.tried}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.ask("", "", nil); err != nil || hop.KeyRefused != c.want || c.want && hop.CredentialID != "cred" {
			t.Errorf("%s: %+v %v", name, hop, err)
		}
	}
}

// What let the hop in decides whether a session counts as one of the
// credential's.
func TestLoginKnowsWhetherTheCredentialDidIt(t *testing.T) {
	old := InteractiveAuthHook
	defer func() { InteractiveAuthHook = old }()
	InteractiveAuthHook = func(context.Context, PromptHop, string, string, []InteractiveAuthPrompt) (PromptReply, error) {
		return PromptReply{Answers: []string{"right"}}, nil
	}
	right, wrong := "right", "wrong"
	for name, c := range map[string]struct {
		cred string
		own  *string
		want bool
	}{
		"the credential's password":      {right, nil, true},
		"after a wrong one of its own":   {right, &wrong, true},
		"the host's own first":           {"other", &right, false},
		"the same one saved twice":       {right, &right, false},
		"typed after a refused one":      {wrong, nil, false},
		"typed, the credential has none": {"", nil, false},
	} {
		m, l := &AuthMaterial{Password: c.cred}, &hopLogin{}
		l.offers("cred", m)
		if ok, seen := handshakeWith(t, targetAuthMethods(m, c.own, true, l)); !ok || l.byCredential() != c.want {
			t.Errorf("%s: let in %v with %q, by the credential %v", name, ok, seen, l.byCredential())
		}
	}

	// A key the server took and wanted a code after; one it refused.
	for _, partial := range []bool{true, false} {
		l := &hopLogin{}
		l.sends(true)
		c := &ssh.ClientAuthContext{TriedMethods: []string{"publickey"}}
		if partial {
			c.PartialSuccessMethods = []string{"publickey"}
		}
		if _, err := l.nextMethod(c); err != nil || l.byCredential() != partial {
			t.Errorf("partial %v: %v %v", partial, l.byCredential(), err)
		}
	}
}

// An expired password is taken before the server asks for a new one, which the
// user types; a second question for the same one means it was refused.
func TestKeyboardInteractiveSaysWhosePasswordItWas(t *testing.T) {
	old := InteractiveAuthHook
	defer func() { InteractiveAuthHook = old }()
	InteractiveAuthHook = func(_ context.Context, _ PromptHop, _, _ string, p []InteractiveAuthPrompt) (PromptReply, error) {
		return PromptReply{Answers: make([]string, len(p))}, nil
	}
	for last, want := range map[string]bool{"New password: ": true, "Verification code: ": true, "Password: ": false, "Access denied, try again. Password: ": false} {
		l := &hopLogin{}
		fill := &kiAutofill{password: "saved", sends: func(pw string) { l.sends(pw == "saved") }}
		ask := interactiveKI(l, fill).(ssh.KeyboardInteractiveChallenge)
		for _, q := range []string{"Password: ", last} {
			if _, err := ask("", "", []string{q}, []bool{false}); err != nil {
				t.Fatal(err)
			}
		}
		if l.byCredential() != want {
			t.Errorf("after %q: %v", last, l.byCredential())
		}
	}
	for _, rounds := range [][][]string{{{"Password: "}, {"New password: "}, {"Re-enter password: "}}, {{"Password: "}, {"New password: ", "Re-enter password: "}}, {{"Password: ", "New password: ", "Re-enter password: "}}, {{"Password: ", "New password: "}, {"Re-enter password: "}}, {{"Do you confirm the terms? "}, {"Password: "}}} {
		l := &hopLogin{}
		ask := interactiveKI(l, &kiAutofill{password: "saved", sends: func(pw string) { l.sends(pw == "saved") }}).(ssh.KeyboardInteractiveChallenge)
		for _, qs := range rounds {
			if _, err := ask("", "", qs, make([]bool, len(qs))); err != nil {
				t.Fatal(err)
			}
		}
		if !l.byCredential() || l.pwRefused {
			t.Errorf("%q: by the credential %v, refused %v", rounds, l.byCredential(), l.pwRefused)
		}
	}
}

func TestRefusedKnowsAnotherTry(t *testing.T) {
	for _, c := range []struct {
		rounds [][]string
		want   []bool // of the last round
	}{
		{[][]string{{"Password: "}, {"Password: "}}, []bool{true}},
		{[][]string{{"Password: "}, {"Access denied, try again. Password: "}}, []bool{true}},
		{[][]string{{"Password: "}, {"Sorry, wrong password. Password for harold: "}}, []bool{true}},
		{[][]string{{"Password: "}, {"Password incorrect, please re-enter your password: "}}, []bool{true}},
		{[][]string{{"Password: "}, {"Current password: "}}, []bool{false}},
		{[][]string{{"Password: "}, {"Verification code: "}}, []bool{false}},
		{[][]string{{"Password: "}, {"New password: ", "Re-enter password: "}}, []bool{false, false}},
		{[][]string{{"Password: "}, {"New password: "}, {"Re-enter password: "}}, []bool{false}},
		{[][]string{{"Password: ", "New password: ", "Re-enter password: "}}, []bool{false, false, false}},
		{[][]string{{"Password: ", "New password: ", "Re-enter password: "}, {"Password: ", "New password: ", "Re-enter password: "}}, []bool{false, false, false}},
		{[][]string{{"Password: ", "New password: "}, {"Wrong password, try again: ", "New password: "}}, []bool{true, false}},
		{[][]string{{"Password: ", "New password: "}, {"Re-enter password: "}}, []bool{false}},
		{[][]string{{"Password: ", "New password: "}, {"Verification code: "}, {"Re-enter password: "}}, []bool{false}},
		{[][]string{{"Do you confirm the terms? "}, {"Password: "}, {"Password: "}}, []bool{true}},
		{[][]string{{"Enter the new verification code: "}, {"Password: "}, {"Password: "}}, []bool{true}},
	} {
		f := &kiAutofill{password: "saved"}
		for _, qs := range c.rounds {
			f.answer(qs, make([]bool, len(qs)))
		}
		for i, want := range c.want {
			if f.refused(i) != want {
				t.Errorf("%q: question %d refused %v", c.rounds, i, !want)
			}
		}
	}
}
