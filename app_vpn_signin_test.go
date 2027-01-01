package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

func signInApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("XDG_DATA_HOME"))
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &App{db: db, wgman: wg.NewManager(), nbman: tunnelhelper.NewManager(nil)}
}

func TestBrowserLoginKnown(t *testing.T) {
	for _, c := range []struct {
		kind, version string
		ok            bool
	}{
		{kindNetbird, "netbird-v1.12", false},
		{kindNetbird, "netbird-v1.13", true},
		{kindNetbird, "netbird-v1.13-rc1", true},
		{kindNetbird, "netbird-v2", true},
		{kindNetbird, "helper-v1.3", false},
		{kindTailscale, "tailscale-v1.9", false},
		{kindTailscale, "tailscale-v1.10", true},
		{kindTailscale, "dev", true},
		{kindTailscale, "", true},
	} {
		if err := browserLoginKnown(c.kind, c.version); (err == nil) != c.ok {
			t.Errorf("%s %q: %v, want ok %v", c.kind, c.version, err, c.ok)
		}
	}
}

func TestVPNIdentityKept(t *testing.T) {
	signInApp(t)
	if got := loadVPNIdentity("p"); got != "" {
		t.Errorf("none saved: %q", got)
	}
	if err := saveVPNIdentity("p", "private-key"); err != nil {
		t.Fatal(err)
	}
	if got := loadVPNIdentity("p"); got != "private-key" {
		t.Errorf("read back %q", got)
	}
	b, _ := os.ReadFile(vpnIdentityPath("p"))
	if strings.Contains(string(b), "private-key") {
		t.Error("stored in the clear")
	}
	// Copied from another machine: it does not open, so this one signs in.
	b[len(b)-1] ^= 1
	_ = os.WriteFile(vpnIdentityPath("p"), b, 0o600)
	if got := loadVPNIdentity("p"); got != "" {
		t.Errorf("a file that does not open gave %q", got)
	}
}

func TestSignInNow(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, c := range []struct {
		name string
		rec  signInRecord
		ok   bool
		want VPNSignIn
	}{
		{"never", signInRecord{}, false, VPNSignIn{}},
		{"no end", signInRecord{}, true, VPNSignIn{SignedIn: true}},
		{"running", signInRecord{Expires: 1001}, true, VPNSignIn{SignedIn: true, Expires: 1001}},
		{"ended while off", signInRecord{Expires: 1000}, true, VPNSignIn{Expires: 1000, Expired: true}},
		{"told it ended", signInRecord{Expires: 5000, Expired: true}, true, VPNSignIn{Expires: 5000, Expired: true}},
	} {
		if got := signInNow(c.rec, c.ok, now); *got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, *got, c.want)
		}
	}
}

func TestBrowserLoginOptionsRecord(t *testing.T) {
	a := signInApp(t)
	row := &store.NetworkProfile{ID: "p", Name: "lab"}
	var opts tunnelhelper.Options
	a.browserLoginOptions(row, kindTailscale, &opts)
	end := time.Now().Add(time.Hour).Unix()
	opts.OnLogin(tunnelhelper.LoginState{Expires: end})
	if s := vpnSignInFor("p", kindTailscale, loginBrowser); !s.SignedIn || s.Expires != end {
		t.Errorf("after the sign-in: %+v", s)
	}
	signInWarn.Lock()
	armed := signInWarn.m["p"] != nil
	signInWarn.Unlock()
	if !armed {
		t.Error("no notice before the end")
	}
	opts.OnLogin(tunnelhelper.LoginState{Expired: true})
	if s := vpnSignInFor("p", kindTailscale, loginBrowser); s.SignedIn || !s.Expired || s.Expires != end {
		t.Errorf("after its end: %+v", s)
	}
	signInWarn.Lock()
	armed = signInWarn.m["p"] != nil
	signInWarn.Unlock()
	if armed {
		t.Error("the notice stays armed")
	}
	if vpnSignInFor("p", kindTailscale, "") != nil {
		t.Error("a profile with a key has no sign-in")
	}
}

// Saving the form: a browser sign-in needs no key and lets go of the old one,
// going back needs one again, and another server starts from no sign-in.
func TestNetbirdProfileLogin(t *testing.T) {
	a := signInApp(t)
	row, err := a.db.CreateNetworkProfile("lab", `{"kind":"netbird","management_url":"https://nb.example.com","device_name":"d","setup_key_credential_id":"c1","mode":"auto"}`)
	if err != nil {
		t.Fatal(err)
	}
	info, err := a.NetworkProfileUpdateNetbird(row.ID, "lab", "https://nb.example.com", "d", "c1", loginBrowser)
	if err != nil {
		t.Fatal(err)
	}
	if n := info.Netbird; n.Login != loginBrowser || n.SetupKeyCredentialID != "" || info.Mode != "auto" || info.SignIn == nil || info.SignIn.SignedIn {
		t.Errorf("browser: %+v, sign-in %+v", n, info.SignIn)
	}
	if err := writeStateFile(signInPath(kindNetbird, row.ID), []byte(`{"expires":0}`)); err != nil {
		t.Fatal(err)
	}
	if info, err = a.NetworkProfileUpdateNetbird(row.ID, "renamed", "https://nb.example.com", "d", "", loginBrowser); err != nil || !info.SignIn.SignedIn {
		t.Errorf("a rename keeps the sign-in: %+v, %v", info, err)
	}
	if info, err = a.NetworkProfileUpdateNetbird(row.ID, "renamed", "https://other.example.com", "d", "", loginBrowser); err != nil || info.SignIn.SignedIn {
		t.Errorf("another server: %+v, %v", info, err)
	}
	if _, err := a.NetworkProfileUpdateNetbird(row.ID, "renamed", "", "d", "", ""); err == nil {
		t.Error("back to a setup key without one")
	}
	if _, err := a.NetworkProfileUpdateNetbird(row.ID, "renamed", "", "d", "c1", "magic"); err == nil {
		t.Error("unknown sign-in method taken")
	}
}

func TestSignOutForgetsHere(t *testing.T) {
	a := signInApp(t)
	row, err := a.db.CreateNetworkProfile("lab", `{"kind":"netbird","login":"browser"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveVPNIdentity(row.ID, "k"); err != nil {
		t.Fatal(err)
	}
	// The plugin is not there, so the server cannot be told: the identity
	// still goes, and the error says what is left to do.
	err = a.NetworkProfileSignOut(row.ID)
	if err == nil || !strings.Contains(err.Error(), "signed out here") {
		t.Errorf("err = %v", err)
	}
	if loadVPNIdentity(row.ID) != "" {
		t.Error("the identity is still here")
	}
}

func TestHelperExitError(t *testing.T) {
	exit := errors.New("exit status 1")
	if got := helperExitError([]byte("noise\n{\"event\":\"error\",\"error\":\"no route\"}\n"), exit); got.Error() != "no route" {
		t.Errorf("got %v", got)
	}
	if got := helperExitError(nil, exit); got != exit {
		t.Errorf("got %v", got)
	}
}
