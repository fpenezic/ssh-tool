package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ssh-tool/internal/creds"
	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

func promptTestApp(t *testing.T) *App {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v := creds.NewVault()
	v.SetPath(filepath.Join(t.TempDir(), "vault.enc"))
	if err := v.Init("pass", false); err != nil {
		t.Fatal(err)
	}
	return &App{ctx: context.Background(), db: db, vault: v, pendingAuthPrompts: map[string]chan authPromptReply{}}
}

// answerNext answers the next prompt that opens.
func answerNext(a *App, answers ...string) {
	go func() {
		for i := 0; i < 200; i++ {
			a.pendingAuthPromptsMu.Lock()
			for id, ch := range a.pendingAuthPrompts {
				delete(a.pendingAuthPrompts, id)
				ch <- authPromptReply{answers: answers}
				a.pendingAuthPromptsMu.Unlock()
				return
			}
			a.pendingAuthPromptsMu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
	}()
}

var pwQuestion = []sshlayer.InteractiveAuthPrompt{{Text: "Password:"}}

// What is typed for a jump host is kept on the bastion's connection, and
// only once the hop let the user in (Commit).
func TestJumpPromptSavesOnTheBastion(t *testing.T) {
	a := promptTestApp(t)
	port := uint16(2200)
	b, err := a.db.CreateConnection(store.NewConnection{Name: "b1", Hostname: "b1.example.com", Overrides: store.InheritableSettings{Port: &port}})
	if err != nil {
		t.Fatal(err)
	}
	hop := sshlayer.PromptHop{Host: "b1.example.com", Port: 2200, Name: "b1", Step: 1, Steps: 1, User: "ana", ConnectionID: b.ID, CanSwitchUser: true}

	// Wrong password with Save ticked, as another user.
	answerNext(a, "typo", "save", "marko")
	r, err := a.promptInteractiveAuth(context.Background(), hop, "", "", pwQuestion)
	if err != nil {
		t.Fatal(err)
	}
	if r.User != "marko" || len(r.Answers) != 1 || r.Answers[0] != "typo" || r.Commit == nil {
		t.Fatalf("reply %+v", r)
	}
	if a.GetConnectionHasPassword(b.ID) {
		t.Fatal("saved before the login worked")
	}
	// Asked again as marko; the right one, ticked.
	hop.User, hop.Switched = "marko", true
	answerNext(a, "right", "save", "marko")
	if r, err = a.promptInteractiveAuth(context.Background(), hop, "", "", pwQuestion); err != nil {
		t.Fatal(err)
	}
	if r.User != "" {
		t.Errorf("unchanged account reported as a switch to %q", r.User)
	}
	r.Commit()
	c, err := a.db.GetConnection(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Overrides.Username == nil || *c.Overrides.Username != "marko" {
		t.Errorf("username not kept: %v", c.Overrides.Username)
	}
	if c.Overrides.Port == nil || *c.Overrides.Port != 2200 {
		t.Error("saving the login dropped the port")
	}
	if c.PasswordVaultKey == nil {
		t.Fatal("password not kept")
	}
	if pw, ok, _ := a.vault.Get(*c.PasswordVaultKey); !ok || pw != "right" {
		t.Error("the wrong password was kept")
	}
}

// Ticked with a wrong password, then unticked: nothing is kept.
func TestJumpPromptUntickedRetryKeepsNothing(t *testing.T) {
	a := promptTestApp(t)
	b, err := a.db.CreateConnection(store.NewConnection{Name: "b1", Hostname: "b1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	hop := sshlayer.PromptHop{Host: "b1.example.com", Port: 22, Name: "b1", Step: 1, Steps: 1, User: "ana", ConnectionID: b.ID}
	answerNext(a, "right", "", "")
	r, err := a.promptInteractiveAuth(context.Background(), hop, "", "", pwQuestion)
	if err != nil {
		t.Fatal(err)
	}
	if r.Commit == nil {
		t.Fatal("a repeated password question must replace the earlier commit")
	}
	r.Commit()
	if a.GetConnectionHasPassword(b.ID) {
		t.Error("an unticked answer was saved")
	}
}

// A login is kept only for the address it worked on, and never over a
// password the connection got while the prompt was open.
func TestSaveTypedLoginChecksTheRecord(t *testing.T) {
	a := promptTestApp(t)
	b, err := a.db.CreateConnection(store.NewConnection{Name: "b1", Hostname: "b1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	a.saveTypedLogin(b.ID, "old.example.com", 22, "marko", "pw")
	if c, _ := a.db.GetConnection(b.ID); c.PasswordVaultKey != nil || c.Overrides.Username != nil {
		t.Error("a login for another address was saved")
	}
	a.saveTypedLogin(b.ID, "b1.example.com", 2222, "marko", "pw")
	if c, _ := a.db.GetConnection(b.ID); c.PasswordVaultKey != nil {
		t.Error("a login for another port was saved")
	}
	if err := a.SetConnectionPassword(b.ID, "mine"); err != nil {
		t.Fatal(err)
	}
	a.saveTypedLogin(b.ID, "B1.example.com", 22, "marko", "pw")
	c, _ := a.db.GetConnection(b.ID)
	if c.Overrides.Username != nil {
		t.Error("half a login was saved")
	}
	if pw, _, _ := a.vault.Get(*c.PasswordVaultKey); pw != "mine" {
		t.Error("a password set meanwhile was overwritten")
	}
}

// A username remembered at the username prompt is dropped when another
// account is typed without Save at the password prompt.
func TestSwitchWithoutSaveForgetsRememberedUser(t *testing.T) {
	a := promptTestApp(t)
	end := beginPromptTarget("db1.example.com", &promptTarget{name: "db1", connID: "c1", offerSave: true})
	answerNext(a, "ana", "remember")
	hop := sshlayer.PromptHop{Host: "db1.example.com", Port: 22}
	if _, err := a.promptUsername(context.Background(), hop); err != nil {
		t.Fatal(err)
	}
	hop.User, hop.CanSwitchUser = "ana", true
	answerNext(a, "pw", "", "marko")
	if _, err := a.promptInteractiveAuth(context.Background(), hop, "", "", pwQuestion); err != nil {
		t.Fatal(err)
	}
	if user, pass := end(); user != "" || pass != "" {
		t.Errorf("would save %q", user)
	}
}

// A bastion without a username takes the target's. A password saved for it
// is kept with that account: another host behind it may bring another one.
func TestJumpPromptSavesBorrowedUser(t *testing.T) {
	a := promptTestApp(t)
	b, err := a.db.CreateConnection(store.NewConnection{Name: "b1", Hostname: "b1.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	hop := sshlayer.PromptHop{Host: "b1.example.com", Port: 22, Name: "b1", Step: 1, Steps: 1, User: "ana", ConnectionID: b.ID, CanSwitchUser: true}
	answerNext(a, "pw", "save", "ana")
	r, err := a.promptInteractiveAuth(context.Background(), hop, "", "", pwQuestion)
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	c, _ := a.db.GetConnection(b.ID)
	if c.PasswordVaultKey == nil || c.Overrides.Username == nil || *c.Overrides.Username != "ana" {
		t.Errorf("password %v kept without its account %v", c.PasswordVaultKey != nil, c.Overrides.Username)
	}
}
