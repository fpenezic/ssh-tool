package main

import (
	"path/filepath"
	"testing"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

func TestApplyDynamicEntryPref(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db}
	f, _ := db.CreateFolder(store.NewFolder{Name: "nb"})
	e := &store.DynamicEntry{FolderID: f.ID, ExternalID: "k1"}
	c := store.Connection{}
	a.applyDynamicEntryPref(&c, e)
	if c.Overrides.Username != nil || c.Overrides.AuthRef != nil {
		t.Fatal("nothing remembered should change nothing")
	}
	// A deleted credential is skipped; the username applies.
	_ = db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: f.ID, ExternalID: "k1", Username: "root", CredentialID: "gone"})
	a.applyDynamicEntryPref(&c, e)
	if c.Overrides.Username == nil || *c.Overrides.Username != "root" || c.Overrides.AuthRef != nil {
		t.Fatalf("overrides = %+v", c.Overrides)
	}
	// The prompt's remember is stored after a success and keeps the
	// remembered credential.
	end := beginPromptTarget("100.90.1.7", &promptTarget{name: "web", dyn: &store.DynamicEntry{FolderID: f.ID, ExternalID: "k1", Name: "web"}})
	ref := promptTargetFor("100.90.1.7")
	if ref == nil || ref.name != "web" {
		t.Fatalf("prompt ref = %+v", ref)
	}
	rememberPromptUser(ref, "admin")
	if got, _ := end(); got != "admin" {
		t.Fatalf("end = %q", got)
	}
	if promptTargetFor("100.90.1.7") != nil {
		t.Fatal("ref should be gone after the connect")
	}
	a.storeRememberedUser(e, "admin")
	if p, _ := db.GetDynamicEntryPref(f.ID, "k1"); p == nil || p.Username != "admin" || p.CredentialID != "gone" {
		t.Fatalf("stored = %+v", p)
	}
}

// Two dynamic connects to one address at once: the prompt cannot tell
// whose it is, so it offers nothing to remember until one ends.
func TestDynPromptCollision(t *testing.T) {
	endA := beginPromptTarget("192.0.2.9", &promptTarget{name: "a"})
	endB := beginPromptTarget("192.0.2.9", &promptTarget{name: "b"})
	if promptTargetFor("192.0.2.9") != nil {
		t.Fatal("ambiguous host should offer no remember")
	}
	endA()
	if r := promptTargetFor("192.0.2.9"); r == nil || r.name != "b" {
		t.Fatalf("after A ends = %+v", r)
	}
	endB()
	if promptTargetFor("192.0.2.9") != nil {
		t.Fatal("registry should be empty")
	}
}

// Only a lone hidden question naming a password is offered for saving.
func TestIsPasswordChallenge(t *testing.T) {
	q := func(echo bool, text string) []sshlayer.InteractiveAuthPrompt {
		return []sshlayer.InteractiveAuthPrompt{{Echo: echo, Text: text}}
	}
	for _, c := range []struct {
		prompts []sshlayer.InteractiveAuthPrompt
		want    bool
	}{
		{q(false, "Password:"), true},
		{q(false, "root@db1.example.com's password: "), true},
		{q(false, "Verification code:"), false},
		{q(false, "One-time password:"), false},
		{q(false, "OTP password: "), false},
		{q(false, "Password (typing hidden):"), true},
		{q(false, "PIN or password:"), false},
		{q(false, "TOTP password:"), false},
		{q(false, "HOTP password:"), false},
		{q(false, "Password and verification code:"), false},
		{q(true, "Password:"), false},
		{append(q(false, "Password:"), q(false, "OTP:")...), false},
		{nil, false},
	} {
		if got := isPasswordChallenge(c.prompts); got != c.want {
			t.Errorf("%+v: got %v", c.prompts, got)
		}
	}
}

// A round asking for the password again drops a noted one; a one-time
// password alone (the second factor) keeps it.
func TestMentionsPassword(t *testing.T) {
	q := func(text string) []sshlayer.InteractiveAuthPrompt {
		return []sshlayer.InteractiveAuthPrompt{{Echo: false, Text: text}}
	}
	for text, want := range map[string]bool{
		"Password:":                       true,
		"Password and verification code:": true,
		"One-time password:":              false,
		"TOTP password:":                  false,
		"Password and TOTP:":              true,
		"One-time-password:":              false,
		"Password and one-time-password:": true,
		"Verification code:":              false,
	} {
		if got := mentionsPassword(q(text)); got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

// The last answer at the prompt decides what is saved: a ticked password
// is kept, an unticked later answer drops it.
func TestPromptTargetSavePass(t *testing.T) {
	tg := &promptTarget{name: "db1", offerSave: true}
	end := beginPromptTarget("db1.example.com", tg)
	if r := promptTargetFor("DB1.example.com"); r != tg {
		t.Fatal("lookup should ignore case")
	}
	savePromptPassword(tg, "first")
	savePromptPassword(tg, "")
	if _, pass := end(); pass != "" {
		t.Fatalf("unticked retry kept %q", pass)
	}
	tg2 := &promptTarget{name: "db1", offerSave: true}
	end2 := beginPromptTarget("db1.example.com", tg2)
	savePromptPassword(tg2, "s3cret")
	if _, pass := end2(); pass != "s3cret" {
		t.Fatalf("pass = %q", pass)
	}
}

// A round asking for the password again with two connects to one host at
// once drops the noted password of both.
func TestClearPromptPasswords(t *testing.T) {
	a := &promptTarget{name: "a", offerSave: true}
	b := &promptTarget{name: "b", offerSave: true}
	endA := beginPromptTarget("192.0.2.20", a)
	endB := beginPromptTarget("192.0.2.20", b)
	savePromptPassword(a, "old")
	clearPromptPasswords("192.0.2.20")
	if _, pass := endA(); pass != "" {
		t.Fatalf("a kept %q", pass)
	}
	endB()
}
