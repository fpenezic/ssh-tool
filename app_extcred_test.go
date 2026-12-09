package main

import (
	"strings"
	"testing"

	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
)

func newExtCredTestApp(t *testing.T) (*App, *store.CredentialRef) {
	t.Helper()
	a := newResolveTestApp(t)
	c, err := a.db.CreateCredential(store.NewCredential{
		Name:        "vpn-login",
		Kind:        store.CredPassword,
		StorageMode: store.StorageManaged,
		Config: map[string]any{"bitwarden_ref": map[string]any{
			"server_id": "srv-elsewhere", "cipher_id": "c1", "field": "password",
		}},
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}
	return a, c
}

// A credential read from a Bitwarden server, on a machine with no
// Bitwarden server registered: listed as an issue, and the VPN login
// prompt that follows says why the password was not filled in.
func TestCredentialStoreIssueNoServerRegistered(t *testing.T) {
	a, c := newExtCredTestApp(t)
	got, err := a.CredentialStoreIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].CredentialID != c.ID || got[0].Store != "bitwarden" {
		t.Fatalf("issues = %+v", got)
	}

	f := &loginFiller{a: a, row: &store.NetworkProfile{Name: "p"}, tag: "openvpn",
		login: loginSources{Username: "alice", PasswordCredentialID: c.ID}}
	_, miss := f.fill(tunnelhelper.AuthChallenge{ID: "1", Fields: []tunnelhelper.AuthField{
		{Key: "u", Name: "username", Kind: "text"},
		{Key: "p", Name: "password", Kind: "password"},
	}})
	if len(miss) != 1 || len(f.notes) != 1 {
		t.Fatalf("missing %v notes %q", miss, f.notes)
	}
	if !strings.Contains(f.notes[0], "vpn-login") || !strings.Contains(f.notes[0], "No Bitwarden / Vaultwarden server is registered on this machine") {
		t.Fatalf("note = %q", f.notes[0])
	}
	if in := withNotes(f.notes, "Enter password"); !strings.HasPrefix(in, f.notes[0]) || !strings.HasSuffix(in, "\n\nEnter password") {
		t.Fatalf("instruction = %q", in)
	}

	// The OpenConnect filler says the same.
	of := &ocAuthFiller{a: a, row: &store.NetworkProfile{Name: "p"}, cfg: &OpenConnectConfig{Username: "alice", PasswordCredentialID: c.ID, SecondPassword: ocSecondPrompt}}
	_, miss = of.fill(tunnelhelper.AuthChallenge{ID: "1", Fields: []tunnelhelper.AuthField{ocField("password", "password", "password")}})
	if len(miss) != 1 || len(of.notes) != 1 || !strings.Contains(of.notes[0], "vpn-login") {
		t.Fatalf("oc missing %v notes %q", miss, of.notes)
	}
}

// Another Bitwarden server registered here: ids differ per machine and
// the registered servers are searched for the item, so the credential is
// not an issue.
func TestCredentialStoreIssueOtherServerRegistered(t *testing.T) {
	a, _ := newExtCredTestApp(t)
	if _, err := a.db.CreateBitwardenServer(store.BitwardenServer{Name: "home", ServerURL: "https://vault.example.com"}); err != nil {
		t.Fatalf("create server: %v", err)
	}
	got, err := a.CredentialStoreIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("issues = %+v, want none", got)
	}
}

func TestWithNotesEmpty(t *testing.T) {
	if got := withNotes(nil, "msg"); got != "msg" {
		t.Fatalf("got %q", got)
	}
	if got := withNotes([]string{"a"}, ""); got != "a" {
		t.Fatalf("got %q", got)
	}
}

// A one-time code source in a store not registered here: the code is
// asked, and the note says why instead of "gave no value".
func TestTOTPSourceNoteNamesTheStore(t *testing.T) {
	a, c := newExtCredTestApp(t)
	code, note := a.totpCodeOrNote(c.ID)
	if code != "" || !strings.Contains(note, "One-time code") || !strings.Contains(note, "No Bitwarden / Vaultwarden server is registered") {
		t.Fatalf("code %q note %q", code, note)
	}
	f := &loginFiller{a: a, row: &store.NetworkProfile{Name: "p"}, tag: "openvpn",
		login: loginSources{Username: "alice", SecondPassword: ocSecondTOTP, SecondCredentialID: c.ID}}
	_, miss := f.fill(tunnelhelper.AuthChallenge{ID: "1", Fields: []tunnelhelper.AuthField{{Key: "r", Name: "response", Kind: "password"}}})
	if len(miss) != 1 || len(f.notes) != 1 || f.notes[0] != note {
		t.Fatalf("missing %v notes %q", miss, f.notes)
	}
}
