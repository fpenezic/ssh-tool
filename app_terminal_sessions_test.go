package main

import (
	"path/filepath"
	"testing"

	"ssh-tool/internal/store"
)

func TestTerminalSessionRowID(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db}
	c, err := db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.CreateTerminalSession(c.ID, "build")
	if err != nil {
		t.Fatal(err)
	}
	if got := a.terminalSessionRow(c.ID, c.ID[:8]+"-build"); got == nil || got.ID != row.ID {
		t.Errorf("row %+v, want %q", got, row.ID)
	}
	for _, tmux := range []string{"", c.ID[:8] + "-gone", "build"} {
		if got := a.terminalSessionRow(c.ID, tmux); got != nil {
			t.Errorf("%q matched %+v", tmux, got)
		}
	}
	if err := a.TerminalSessionEndByName(c.ID, "a;reboot"); err == nil {
		t.Error("a name outside the allowed set was accepted")
	}
}

func TestBecomeSlotRole(t *testing.T) {
	if (slotPurpose{}).roleOf("become_auth_ref") != "cred" {
		t.Error("a terminal connect must ask for an unbound Become password")
	}
	if (slotPurpose{all: true, db: true, kafka: true}).roleOf("become_auth_ref") != "cred" {
		t.Error("purpose all must include it")
	}
	for _, p := range []slotPurpose{{hop: true}, {db: true}, {kafka: true}} {
		if r := p.roleOf("become_auth_ref"); r != "" {
			t.Errorf("%+v asked for the Become password (%q): a bastion hop, a database or Kafka tab do not switch users", p, r)
		}
	}
}

func TestApplyLauncher(t *testing.T) {
	cred := "cred-1"
	base := func() *store.ResolvedSettings {
		return &store.ResolvedSettings{BecomeUser: "app", BecomeMethod: "su", BecomeAuthRef: &cred, InitialCommand: "cd /srv"}
	}
	s := base()
	applyLauncher(s, nil)
	if s.BecomeUser != "app" || s.InitialCommand != "cd /srv" {
		t.Fatalf("no row changed settings: %+v", s)
	}
	off := ""
	s = base()
	applyLauncher(s, &store.TerminalSession{BecomeUser: &off})
	if s.BecomeUser != "" || s.BecomeMethod != "" || s.BecomeAuthRef != nil {
		t.Fatalf("Become off: %+v", s)
	}
	user, method, own := "svc-work", "sudo", ""
	s = base()
	applyLauncher(s, &store.TerminalSession{BecomeUser: &user, BecomeMethod: &method, BecomeAuthRef: &own, StartDir: "/var/log/nginx", Command: "tail -f access.log"})
	if s.BecomeUser != "svc-work" || s.BecomeMethod != "sudo" || s.BecomeAuthRef != nil || s.StartDir != "/var/log/nginx" || s.InitialCommand != "tail -f access.log" {
		t.Fatalf("row overrides: %+v", s)
	}
	s = &store.ResolvedSettings{}
	applyLauncher(s, &store.TerminalSession{BecomeUser: &user})
	if s.BecomeMethod != "sudo" {
		t.Fatalf("a row's user without a method under a connection without Become: %+v", s)
	}
	la := &App{} // a saved connection's key needs no store
	l, err := la.launchFor(&store.TerminalSession{ID: "r", ConnectionID: "0f1e2d3c-x", Name: "nginx logs"})
	if err != nil || l.tmux != "" || l.rowID() != "r" {
		t.Fatalf("launcher: %+v %v", l, err)
	}
	l, _ = la.launchFor(&store.TerminalSession{ConnectionID: "0f1e2d3c-x", Name: "build", Persistent: true})
	if l.tmux != "0f1e2d3c-build" {
		t.Fatalf("persistent: %+v", l)
	}
}

func TestTerminalSessionOpenTab(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db, sessionMeta: map[string]sessionMetaEntry{}}
	c, err := db.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	app := "app"
	row, err := db.CreateTerminalSessionWith(c.ID, store.TerminalSessionInput{Name: "build", Persistent: true, BecomeUser: &app})
	if err != nil {
		t.Fatal(err)
	}
	tmux := c.ID[:8] + "-build"
	a.sessionMeta["asApp"] = sessionMetaEntry{connectionID: c.ID, tmux: tmux, launcher: row.ID, endpoint: "u@h:22|||app"}
	a.sessionMeta["asRoot"] = sessionMetaEntry{connectionID: c.ID, tmux: tmux, launcher: row.ID, endpoint: "u@h:22|||root"}
	a.sessionMeta["oldName"] = sessionMetaEntry{connectionID: c.ID, tmux: c.ID[:8] + "-old", launcher: row.ID, endpoint: "u@h:22|||app"}
	pick := func() string {
		got, err := a.TerminalSessionOpenTab(row.ID, []string{"oldName", "asRoot", "asApp"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := pick(); got != "asApp" {
		t.Fatalf("picked %q, want the tab of app on build", got)
	}
	root := "root"
	if _, err := db.UpdateTerminalSession(row.ID, store.TerminalSessionInput{Name: "build", Persistent: true, BecomeUser: &root}); err != nil {
		t.Fatal(err)
	}
	if got := pick(); got != "asRoot" {
		t.Fatalf("picked %q after the user change, want root's tab", got)
	}
	if _, err := db.UpdateTerminalSession(row.ID, store.TerminalSessionInput{Name: "deploy", Persistent: true, BecomeUser: &app}); err != nil {
		t.Fatal(err)
	}
	if got := pick(); got != "" {
		t.Fatalf("picked %q for a name no tab is on", got)
	}
}

func TestSameLogin(t *testing.T) {
	typed := "bob@h.example.com:22|||"
	if !sameLogin(typed+"|", "@h.example.com:22|||"+"|") {
		t.Fatal("a session with a typed user must match an owner with no user configured")
	}
	if sameLogin(typed+"|", "alice@h.example.com:22|||"+"|") {
		t.Fatal("a configured user must match exactly")
	}
	if !sameLogin("alice@h.example.com:22||||root", "alice@h.example.com:22||||") {
		t.Fatal("the Become user is not part of the login")
	}
	if !sameLogin("bob@example.com@h.example.com:22||||", "@h.example.com:22||||") {
		t.Fatal("a typed user may contain '@'")
	}
	if sameLogin("bob@h2.example.com:22||||", "@h.example.com:22||||") {
		t.Fatal("another host must not match")
	}
}

func TestSameTmuxOwner(t *testing.T) {
	alice := "alice@h.example.com:22||"
	bob := "bob@example.com@h.example.com:22||"
	if !sameTmuxOwner(alice+"|root", bob, "root") {
		t.Fatal("logins switching to the same Become user share its tmux sessions")
	}
	if sameTmuxOwner(alice+"|", bob, "") {
		t.Fatal("without Become the login user owns the session")
	}
	if !sameTmuxOwner(alice+"|", alice, "") {
		t.Fatal("same login must match")
	}
	if sameTmuxOwner("alice@h2.example.com:22|||root", bob, "root") {
		t.Fatal("another host must not match")
	}
}
