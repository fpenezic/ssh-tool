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
