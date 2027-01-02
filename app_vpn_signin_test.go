package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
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
	t.Setenv("HOME", os.Getenv("XDG_DATA_HOME")) // macOS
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
	dir := t.TempDir()
	if got, err := loadVPNIdentity(dir); got != "" || err != nil {
		t.Errorf("none saved: %q, %v", got, err)
	}
	if err := saveVPNIdentity(dir, "private-key"); err != nil {
		t.Fatal(err)
	}
	if got, err := loadVPNIdentity(dir); got != "private-key" || err != nil {
		t.Errorf("read back %q, %v", got, err)
	}
	b, _ := os.ReadFile(vpnIdentityPath(dir))
	if strings.Contains(string(b), "private-key") {
		t.Error("stored in the clear")
	}
	// Copied from another machine: it does not open, so this one signs in.
	b[len(b)-1] ^= 1
	_ = os.WriteFile(vpnIdentityPath(dir), b, 0o600)
	if got, err := loadVPNIdentity(dir); got != "" || !errors.Is(err, errIdentitySealed) {
		t.Errorf("a file that does not open gave %q, %v", got, err)
	}
	// One that cannot be read may open the next time: not the same.
	_ = os.Remove(vpnIdentityPath(dir))
	_ = os.Mkdir(vpnIdentityPath(dir), 0o700)
	if _, err := loadVPNIdentity(dir); err == nil || errors.Is(err, errIdentitySealed) {
		t.Errorf("unreadable: %v", err)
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

func warningArmed(id string) bool {
	signInWarn.Lock()
	defer signInWarn.Unlock()
	return signInWarn.m[id] != nil
}

func TestBrowserLoginRecord(t *testing.T) {
	a := signInApp(t)
	row := &store.NetworkProfile{ID: "p", Name: "lab", ConfigJSON: `{"kind":"tailscale","login":"browser","control_url":"https://hs.example.com"}`}
	l := vpnLoginOf(row)
	var opts tunnelhelper.Options
	a.browserLoginOptions(row, l, &opts)
	// A sign-in without an end is never reported; coming up is enough.
	signedIn(row, l)
	if s := vpnSignInFor(row); !s.SignedIn || s.Expires != 0 {
		t.Errorf("up, nothing reported: %+v", s)
	}
	end := time.Now().Add(time.Hour).Unix()
	opts.OnLogin(tunnelhelper.LoginState{Expires: end})
	signedIn(row, l) // the start returns after the report: it must not undo it
	if s := vpnSignInFor(row); !s.SignedIn || s.Expires != end {
		t.Errorf("after the report: %+v", s)
	}
	if !warningArmed("p") {
		t.Error("no notice before the end")
	}
	opts.OnLogin(tunnelhelper.LoginState{Expired: true})
	if s := vpnSignInFor(row); s.SignedIn || !s.Expired || s.Expires != end {
		t.Errorf("after its end: %+v", s)
	}
	if warningArmed("p") {
		t.Error("the notice stays armed")
	}
	signedIn(row, l)
	if s := vpnSignInFor(row); !s.SignedIn || s.Expired || s.Expires != 0 {
		t.Errorf("signed in again: %+v", s)
	}
	other := *row
	other.ConfigJSON = `{"kind":"tailscale","login":"browser","control_url":"https://other.example.com"}`
	if s := vpnSignInFor(&other); s.SignedIn || s.Expired {
		t.Errorf("another server (changed on another computer): %+v", s)
	}
	other.ConfigJSON = `{"kind":"tailscale","auth_key_credential_id":"c"}`
	if vpnSignInFor(&other) != nil {
		t.Error("a profile with a key has no sign-in")
	}
}

// A key that is not known to be registered: no sign-in to show, but one to
// sign out.
func TestPendingIdentity(t *testing.T) {
	a := signInApp(t)
	row, err := a.db.CreateNetworkProfile("lab", `{"kind":"netbird","login":"browser"}`)
	if err != nil {
		t.Fatal(err)
	}
	l := vpnLoginOf(row)
	var opts tunnelhelper.Options
	a.browserLoginOptions(row, l, &opts)
	opts.OnIdentity("k")
	if s := vpnSignInFor(row); s.SignedIn || s.Expired {
		t.Errorf("before the registration: %+v", s)
	}
	env, err := a.vpnSignInStart(row, l, "")()
	if err != nil || !slices.Contains(env, "SSHTOOL_NB_IDENTITY=k") {
		t.Errorf("the next start uses it: %v, %v", env, err)
	}
	// A start that waited while the profile was edited.
	if _, err := a.db.UpdateNetworkProfile(row.ID, "lab", `{"kind":"netbird","login":"browser","management_url":"https://other.example.com"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.vpnSignInStart(row, l, "")(); err == nil {
		t.Errorf("the old profile went ahead: %v", err)
	}
	if k, _ := loadVPNIdentity(netbirdStateDir(row.ID)); k != "k" {
		t.Error("and took the key")
	}
	opts.OnLogin(tunnelhelper.LoginState{})
	if s := vpnSignInFor(row); !s.SignedIn {
		t.Errorf("registered: %+v", s)
	}
}

// An old sign-in with less left than the warning is announced at once, one
// made just now is not.
func TestWarnSignInEnds(t *testing.T) {
	a := signInApp(t)
	now := time.Now()
	soon := now.Add(signInWarnBefore / 2).Unix()
	a.warnSignInEnds("fresh", "lab", soon, true, now)
	if warningArmed("fresh") {
		t.Error("told the moment it began")
	}
	if in := signInCheckIn(soon, now); in != 0 {
		t.Errorf("due in %v", in)
	}
	a.warnSignInEnds("long", "lab", now.Add(time.Hour).Unix(), true, now)
	if !warningArmed("long") {
		t.Error("a long one is announced before its end")
	}
	armSignInWarning("long", 0, nil)
}

// The callback of a timer that a renewal replaced leaves the new one alone.
func TestReplacedWarning(t *testing.T) {
	var old *time.Timer
	ran := make(chan struct{})
	armSignInWarning("w", 0, func(self *time.Timer) { old = self; close(ran) })
	<-ran
	armSignInWarning("w", time.Hour, func(*time.Timer) {})
	armSignInWarningAfter("w", old, 0, nil)
	if !warningArmed("w") {
		t.Error("the old one took the new one down")
	}
	armSignInWarning("w", 0, nil)
}

// A sign-in that ends before its start is recorded stays ended.
func TestEndedBeforeReady(t *testing.T) {
	a := signInApp(t)
	row, err := a.db.CreateNetworkProfile("lab", `{"kind":"tailscale","login":"browser"}`)
	if err != nil {
		t.Fatal(err)
	}
	l := vpnLoginOf(row)
	if _, err := a.vpnSignInStart(row, l, "")(); err != nil {
		t.Fatal(err)
	}
	if rec, ok := loadSignIn(tailscaleStateDir(row.ID)); !ok || !rec.Pending {
		t.Errorf("a start leaves something to sign out: %+v, %v", rec, ok)
	}
	var opts tunnelhelper.Options
	a.browserLoginOptions(row, l, &opts)
	opts.OnLogin(tunnelhelper.LoginState{Expired: true})
	opts.OnReady()
	if s := vpnSignInFor(row); s.SignedIn || !s.Expired {
		t.Errorf("after the end: %+v", s)
	}
}

func TestSignInCheckIn(t *testing.T) {
	now := time.Unix(100000, 0)
	for _, c := range []struct {
		left time.Duration
		want time.Duration
	}{
		{10 * time.Hour, signInWarnCheck}, // looks at the clock again: the computer may sleep
		{signInWarnBefore + 20*time.Second, 20 * time.Second},
		{signInWarnBefore, 0},
		{time.Minute, 0},
	} {
		if got := signInCheckIn(now.Add(c.left).Unix(), now); got != c.want {
			t.Errorf("%v left: %v, want %v", c.left, got, c.want)
		}
	}
}

// gone waits for a background sign-out (without a plugin it fails at once)
// and returns what is left of the kind's state directories.
func gone(t *testing.T, kind string, n int) []string {
	t.Helper()
	var left []string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		left = nil
		entries, _ := os.ReadDir(filepath.Dir(vpnStateDir(kind, "x")))
		for _, e := range entries {
			left = append(left, e.Name())
		}
		if len(left) == n {
			break
		}
	}
	return left
}

// A profile deleted or changed on another computer and pulled here.
func TestVPNMachineAfterPull(t *testing.T) {
	a := signInApp(t)
	keep, err := a.db.CreateNetworkProfile("keep", `{"kind":"netbird","login":"browser","management_url":"https://nb.example.com"}`)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(id, server string) {
		updateSignIn(netbirdStateDir(id), func(r *signInRecord) { r.Server = server })
	}
	sign(keep.ID, "https://nb.example.com")
	sign("deleted", "https://nb.example.com")
	sign("quit"+leftSuffix+"1", "")
	if err := os.MkdirAll(netbirdStateDir("by-setup-key"), 0o700); err != nil {
		t.Fatal(err)
	}
	a.sweepVPNMachines(false)
	// Without the plugin the sign-out fails, and is kept for the next start.
	if left := gone(t, kindNetbird, 4); len(left) != 4 || !slices.Contains(left, keep.ID) || slices.Contains(left, "deleted") {
		t.Errorf("after a pull: %v", left)
	}
	a.sweepVPNMachines(true) // the one of an unknown, old age is given up
	if left := gone(t, kindNetbird, 3); len(left) != 3 || slices.Contains(left, "quit"+leftSuffix+"1") {
		t.Errorf("at the start: %v", left)
	}
	if err := a.settleVPNMachine(keep); err != nil {
		t.Error(err)
	}
	if _, ok := loadSignIn(netbirdStateDir(keep.ID)); !ok {
		t.Error("the profile's own sign-in was retired")
	}
	// Another server, changed elsewhere and never connected here again.
	if _, err := a.db.UpdateNetworkProfile(keep.ID, "keep", `{"kind":"netbird","login":"browser","management_url":"https://other.example.com"}`); err != nil {
		t.Fatal(err)
	}
	a.sweepVPNMachines(false)
	if _, ok := loadSignIn(netbirdStateDir(keep.ID)); ok {
		t.Error("another server's sign-in kept")
	}
}

// A node an auth key joined is not a browser sign-in.
func TestTailscaleKeyNodeRetired(t *testing.T) {
	a := signInApp(t)
	row := &store.NetworkProfile{ID: "p", Name: "lab", ConfigJSON: `{"kind":"tailscale","auth_key_credential_id":"c"}`}
	state := filepath.Join(tailscaleStateDir("p"), "tailscaled.state")
	if err := writeStateFile(state, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	a.settleVPNMachine(row)
	if _, err := os.Stat(state); err != nil {
		t.Fatal("a profile with a key lost its node")
	}
	row.ConfigJSON = `{"kind":"tailscale","login":"browser"}`
	a.settleVPNMachine(row)
	if _, err := os.Stat(state); err == nil {
		t.Error("the auth key's node would pass for a browser sign-in")
	}
	l := vpnLoginOf(row)
	if err := writeStateFile(state, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	signedIn(row, l)
	a.settleVPNMachine(row)
	if _, err := os.Stat(state); err != nil {
		t.Error("its own sign-in was retired")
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
	if err := writeStateFile(signInPath(netbirdStateDir(row.ID)), []byte(`{"server":"https://nb.example.com"}`)); err != nil {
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
	dir := netbirdStateDir(row.ID)
	updateSignIn(dir, func(*signInRecord) {})
	if err := saveVPNIdentity(dir, "k"); err != nil {
		t.Fatal(err)
	}
	// The plugin is not there, so the server cannot be told: the identity
	// still goes, and the error says what is left to do.
	err = a.NetworkProfileSignOut(row.ID)
	if err == nil || !strings.Contains(err.Error(), "still in the network") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the profile still has the identity")
	}
	// The key is the only way to remove the device later.
	left := gone(t, kindNetbird, 1)
	if len(left) != 1 {
		t.Fatalf("left: %v", left)
	}
	rec, _ := loadSignIn(filepath.Join(filepath.Dir(dir), left[0]))
	if k, _ := loadVPNIdentity(filepath.Join(filepath.Dir(dir), left[0])); k != "k" || !rec.Told {
		t.Errorf("kept for the next start: key %q, %+v", k, rec)
	}
}

func TestReachedDirectly(t *testing.T) {
	a := signInApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if !a.reachedDirectly(context.Background(), ln.Addr().String()) {
		t.Error("a host that answers")
	}
	ln.Close()
	if a.reachedDirectly(context.Background(), ln.Addr().String()) {
		t.Error("nobody there")
	}
}

// Saved by an app that does not know the field yet: still a browser sign-in.
func TestLoginFieldDropped(t *testing.T) {
	for config, want := range map[string]string{
		`{"kind":"netbird"}`: loginBrowser,
		`{"kind":"netbird","setup_key_credential_id":"c"}`:  "",
		`{"kind":"tailscale","auth_key_credential_id":""}`:  loginBrowser,
		`{"kind":"tailscale","auth_key_credential_id":"c"}`: "",
		`{"kind":"tailscale","login":"browser"}`:            loginBrowser,
	} {
		if got := vpnLoginOf(&store.NetworkProfile{ConfigJSON: config}).login; got != want {
			t.Errorf("%s: %q", config, got)
		}
	}
}

func TestHelperExitError(t *testing.T) {
	exit := errors.New("exit status 1")
	if got := helperExitError([]byte("noise\n{\"event\":\"error\",\"error\":\"no route\"}\n"), exit); got.Error() != "no route" {
		t.Errorf("got %v", got)
	}
	final := helperExitError([]byte(`{"event":"error","error":"not allowed","final":true}`), exit)
	if final.Error() != "not allowed" || !errors.Is(final, errCannotSignOut) {
		t.Errorf("final: %v", final)
	}
	if got := helperExitError(nil, exit); got != exit {
		t.Errorf("got %v", got)
	}
}
