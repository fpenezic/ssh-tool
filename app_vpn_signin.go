package main

// Browser sign-in of NetBird and Tailscale profiles.
//
// Besides a setup key / auth key, a profile can join the way the vendor's own
// client does: the account's sign-in page opens in the browser, once per
// machine and again when the sign-in ends. What belongs to this machine stays
// on it: the profile (server, device name, way of signing in) syncs, the
// machine's key and the state of its sign-in live in the profile's state
// directory, so every synced machine signs in itself and is a device of its
// own.
//
// NetBird's helper hands the key over (identity event) and gets it back at
// every start; it is kept sealed for this machine and user. Tailscale keeps
// its own in the state directory.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
)

// loginBrowser is the Login value of a profile that signs in in the browser.
const loginBrowser = "browser"

const (
	// browserLoginReady: the helper allows five minutes for the page, and the
	// start around it has its own limits.
	browserLoginReady = 7 * time.Minute
	// browserRenewTimeout is for one renewal of a running tunnel's sign-in.
	browserRenewTimeout = 6 * time.Minute
	// signInWarnBefore is how long before the end of a sign-in the user is
	// told, while the tunnel is up.
	signInWarnBefore = 15 * time.Minute
)

// VPNSignIn is this machine's browser sign-in of one profile.
type VPNSignIn struct {
	// SignedIn: this machine joined and its sign-in has not ended.
	SignedIn bool `json:"signed_in"`
	// Expires is when it ends (unix seconds), 0 = not known, or never.
	Expires int64 `json:"expires"`
	// Expired: it was signed in, and has to sign in again.
	Expired bool `json:"expired"`
}

func checkVPNLogin(login string) error {
	if login != "" && login != loginBrowser {
		return fmt.Errorf("unknown sign-in method %q", login)
	}
	return nil
}

// browserLoginSince is the first plugin release that knows --login browser.
var browserLoginSince = map[string]string{kindNetbird: "1.13", kindTailscale: "1.10"}

func browserLoginSupported(kind, exe string) error {
	return browserLoginKnown(kind, pluginVersion(exe))
}

// browserLoginKnown refuses a plugin too old for a browser sign-in: it stops
// on the unknown flag, or waits a minute for a key it was not given. A build
// without a release version is let through.
func browserLoginKnown(kind, version string) error {
	_, v, ok := strings.Cut(version, "-v")
	v, _, _ = strings.Cut(v, "-") // a test build, "1.13-rc1"
	if !ok || !olderVersion(v, browserLoginSince[kind]) {
		return nil
	}
	return fmt.Errorf("the installed %s plugin (%s) cannot sign in through the browser: update it in Settings -> Network profiles -> Plugins & proxy", pluginKindTitles[kind], version)
}

// olderVersion compares dotted numbers ("1.9" < "1.10"); a part that is not
// a number counts as 0.
func olderVersion(v, than string) bool {
	a, b := strings.Split(v, "."), strings.Split(than, ".")
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y int
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func vpnStateDir(kind, id string) string {
	if kind == kindTailscale {
		return tailscaleStateDir(id)
	}
	return netbirdStateDir(id)
}

// --- this machine's NetBird key

func vpnIdentityPath(id string) string { return filepath.Join(netbirdStateDir(id), "identity") }

// loadVPNIdentity returns "" when the machine has none it can use. One that
// does not open (the files were copied to another machine or user) is the
// same as none: this machine signs in and gets its own.
func loadVPNIdentity(id string) string {
	sealed, err := os.ReadFile(vpnIdentityPath(id))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("vpn sign-in: read the identity of %s: %v", id, err)
		}
		return ""
	}
	key, err := creds.OpenForThisUser(sealed)
	if err != nil {
		log.Printf("vpn sign-in: the identity of %s does not open on this machine, a new sign-in is needed: %v", id, err)
		return ""
	}
	return string(key)
}

func saveVPNIdentity(id, key string) error {
	sealed, err := creds.SealForThisUser([]byte(key))
	if err != nil {
		return err
	}
	return writeStateFile(vpnIdentityPath(id), sealed)
}

// writeStateFile replaces a file whole.
func writeStateFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// --- the state of the sign-in

// signInRecord is the state file: it exists while this machine is signed in
// or was until the sign-in ended.
type signInRecord struct {
	Expires int64 `json:"expires"`
	Expired bool  `json:"expired"`
}

func signInPath(kind, id string) string { return filepath.Join(vpnStateDir(kind, id), "signin.json") }

func loadSignIn(kind, id string) (signInRecord, bool) {
	var rec signInRecord
	b, err := os.ReadFile(signInPath(kind, id))
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return signInRecord{}, false
	}
	return rec, true
}

// forgetSignInState drops only what is known about the sign-in; the
// machine's identity stays.
func forgetSignInState(kind, id string) {
	_ = os.Remove(signInPath(kind, id))
	armSignInWarning(id, 0, nil)
}

func vpnSignInFor(id, kind, login string) *VPNSignIn {
	if login != loginBrowser {
		return nil
	}
	rec, ok := loadSignIn(kind, id)
	return signInNow(rec, ok, time.Now())
}

func signInNow(rec signInRecord, ok bool, now time.Time) *VPNSignIn {
	if !ok {
		return &VPNSignIn{}
	}
	expired := rec.Expired || rec.Expires > 0 && rec.Expires <= now.Unix()
	return &VPNSignIn{SignedIn: !expired, Expires: rec.Expires, Expired: expired}
}

// signInWarn holds the timer of each running profile's "ends soon" notice.
var signInWarn = struct {
	sync.Mutex
	m map[string]*time.Timer
}{m: map[string]*time.Timer{}}

// armSignInWarning replaces the profile's notice timer; fn nil only stops it.
func armSignInWarning(id string, in time.Duration, fn func()) {
	signInWarn.Lock()
	defer signInWarn.Unlock()
	if t := signInWarn.m[id]; t != nil {
		t.Stop()
		delete(signInWarn.m, id)
	}
	if fn != nil {
		signInWarn.m[id] = time.AfterFunc(in, fn)
	}
}

// browserLoginOptions adds what a browser sign-in reports to a start.
func (a *App) browserLoginOptions(row *store.NetworkProfile, kind string, opts *tunnelhelper.Options) {
	id, name := row.ID, row.Name
	opts.ReadyTimeout = browserLoginReady
	opts.OnIdentity = func(key string) {
		if err := saveVPNIdentity(id, key); err != nil {
			log.Printf("vpn sign-in: keep the identity of %s: %v", name, err)
			a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in could not be saved (%v), the next start asks for it again.", name, err))
		}
	}
	opts.OnLogin = func(l tunnelhelper.LoginState) {
		rec := signInRecord(l)
		if l.Expired {
			// The event says only that; keep the date it ended.
			if old, ok := loadSignIn(kind, id); ok {
				rec.Expires = old.Expires
			}
		}
		b, _ := json.Marshal(rec)
		if err := writeStateFile(signInPath(kind, id), b); err != nil {
			log.Printf("vpn sign-in: keep the state of %s: %v", name, err)
		}
		if l.Expired {
			armSignInWarning(id, 0, nil)
			a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in has ended and the tunnel is down. Connect it to sign in again.", name))
		} else {
			a.warnSignInEnds(id, name, l.Expires, time.Now())
		}
		EventsEmit("network_tunnel_changed", id)
	}
}

// warnSignInEnds schedules the notice before a running tunnel's sign-in ends.
// A sign-in shorter than that warning is not announced: it would be told the
// moment it began.
func (a *App) warnSignInEnds(id, name string, expires int64, now time.Time) {
	in := time.Unix(expires, 0).Add(-signInWarnBefore).Sub(now)
	if expires == 0 || in <= 0 {
		armSignInWarning(id, 0, nil)
		return
	}
	armSignInWarning(id, in, func() {
		if a.nbman.Get(id) == nil {
			return
		}
		a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in ends at %s and the tunnel goes down with it. Renew it on the profile (Renew sign-in).",
			name, time.Unix(expires, 0).Format("15:04")))
	})
}

func (a *App) signInNotice(id, msg string) {
	log.Printf("vpn sign-in: %s", msg)
	EventsEmit("network_notice", map[string]string{"level": "warn", "profile_id": id, "message": msg})
}

// NetworkProfileRenewSignIn signs this machine in again while the profile's
// tunnel stays up. It returns when the browser login is done.
func (a *App) NetworkProfileRenewSignIn(id string) (*NetworkProfileInfo, error) {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("the network profile was deleted")
	}
	p := a.nbman.Get(id)
	if p == nil {
		return nil, fmt.Errorf("the tunnel is down: Connect signs in when it is needed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRenewTimeout)
	defer cancel()
	if err := p.Login(ctx); err != nil {
		return nil, fmt.Errorf("renew the sign-in: %w", err)
	}
	a.recordAudit("network.profile.signin_renew", id, map[string]string{"name": row.Name})
	info := a.infoFor(*row)
	return &info, nil
}

// NetworkProfileSignOut stops the tunnel, removes this machine from the
// network and forgets its identity here. The identity goes even when the
// server cannot be told; the error says so then.
func (a *App) NetworkProfileSignOut(id string) error {
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return err
	}
	if row == nil {
		return fmt.Errorf("the network profile was deleted")
	}
	a.NetworkProfileStop(id) // holds background starts too: one would sign in again
	srvErr := helperSignOut(row)
	if err := forgetVPNState(row); err != nil {
		return fmt.Errorf("remove this computer's sign-in: %w", err)
	}
	armSignInWarning(id, 0, nil)
	a.recordAudit("network.profile.signout", id, map[string]string{"name": row.Name})
	EventsEmit("network_tunnel_changed", id)
	if srvErr != nil {
		return fmt.Errorf("signed out here, but the server was not told (%w): remove this device in the %s console", srvErr, pluginKindTitles[parsePolicy(row.ConfigJSON).Kind])
	}
	return nil
}

// forgetVPNMachine cleans up after a deleted profile. A machine that joined
// in the browser is a lasting device, so it is taken off the network too, in
// the background: a delete does not wait for a server.
func (a *App) forgetVPNMachine(row *store.NetworkProfile) {
	kind := parsePolicy(row.ConfigJSON).Kind
	armSignInWarning(row.ID, 0, nil)
	if _, ok := loadSignIn(kind, row.ID); !ok {
		_ = forgetVPNState(row)
		return
	}
	go func() {
		if err := helperSignOut(row); err != nil {
			log.Printf("vpn sign-in: sign out of the deleted profile %s: %v", row.Name, err)
		}
		if err := forgetVPNState(row); err != nil {
			log.Printf("vpn sign-in: clean up the deleted profile %s: %v", row.Name, err)
		}
	}()
}

func forgetVPNState(row *store.NetworkProfile) error {
	return os.RemoveAll(vpnStateDir(parsePolicy(row.ConfigJSON).Kind, row.ID))
}

// helperSignOut runs the plugin once to take this machine off the network.
func helperSignOut(row *store.NetworkProfile) error {
	kind := parsePolicy(row.ConfigJSON).Kind
	dir := vpnStateDir(kind, row.ID)
	exe, ok := pluginPath(kind)
	if !ok {
		return fmt.Errorf("the %s plugin is not installed", pluginKindTitles[kind])
	}
	if err := browserLoginSupported(kind, exe); err != nil {
		return err
	}
	args := []string{"--logout", "--state-dir", dir}
	var env []string
	switch kind {
	case kindNetbird:
		key := loadVPNIdentity(row.ID)
		if key == "" {
			return nil // never signed in here
		}
		var cfg NetbirdConfig
		if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
			return err
		}
		if cfg.ManagementURL != "" {
			args = append(args, "--management", cfg.ManagementURL)
		}
		env = []string{"SSHTOOL_NB_IDENTITY=" + key}
	case kindTailscale:
		if _, err := os.Stat(dir); err != nil {
			return nil
		}
		var cfg TailscaleConfig
		if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
			return err
		}
		if cfg.ControlURL != "" {
			args = append(args, "--control", cfg.ControlURL)
		}
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(cmd.Environ(), env...)
	hideConsole(cmd)
	out, err := cmd.Output()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("no answer in time")
	}
	return helperExitError(out, err)
}

// helperExitError is the helper's own error event, else how it ended.
func helperExitError(out []byte, err error) error {
	for _, line := range strings.Split(string(out), "\n") {
		var ev struct{ Event, Error string }
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Event == "error" && ev.Error != "" {
			return errors.New(ev.Error)
		}
	}
	return err
}
