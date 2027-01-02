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
// A machine that signed in is a lasting device on the vendor's side, so what
// ends the profile's use of it also takes it off there: Sign out, a deleted
// profile, another server or way of signing in, whether changed here or
// pulled from another computer (retireVPNMachine). The record next to the key
// says which server that is.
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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
)

// loginBrowser is the Login value of a profile that signs in in the browser.
const loginBrowser = "browser"

const (
	// browserLoginReady: the helper allows five minutes for the page, after
	// up to five of waiting for another sign-in to free the callback port,
	// and the start around it has its own limits.
	browserLoginReady = 13 * time.Minute
	// browserRenewTimeout is for one renewal of a running tunnel's sign-in.
	browserRenewTimeout = 12 * time.Minute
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

func vpnIdentityPath(dir string) string { return filepath.Join(dir, "identity") }

// errIdentitySealed: there is a key, and it does not open for this machine
// and user (the files were copied here, or the system's own key changed).
var errIdentitySealed = errors.New("this computer's identity does not open")

// loadVPNIdentity returns "" when the state directory has none.
func loadVPNIdentity(dir string) (string, error) {
	sealed, err := os.ReadFile(vpnIdentityPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read this computer's identity: %w", err)
	}
	key, err := creds.OpenForThisUser(sealed)
	if err != nil {
		return "", fmt.Errorf("%w (%v)", errIdentitySealed, err)
	}
	return string(key), nil
}

func saveVPNIdentity(dir, key string) error {
	sealed, err := creds.SealForThisUser([]byte(key))
	if err != nil {
		return err
	}
	return writeStateFile(vpnIdentityPath(dir), sealed)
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

// signInRecord is the state file: it exists while this machine is a device of
// the profile's network, also after the sign-in ended.
type signInRecord struct {
	Expires int64 `json:"expires"`
	Expired bool  `json:"expired"`
	// Server and Name are the profile's when it signed in: a profile changed
	// or deleted since (on another computer too) no longer says where this
	// machine has to be signed out.
	Server string `json:"server"`
	Name   string `json:"name"`
	// Device is the name this machine has there (Tailscale: a sign-out
	// reports it, and would rename the device otherwise).
	Device string `json:"device"`
	// Pending: the key exists, and the server may or may not know it yet.
	Pending bool `json:"pending,omitempty"`
	// Told: the user was told that a sign-out failed; it is tried again
	// without another message.
	Told bool `json:"told,omitempty"`
	// Quiet: see leftVPNState.
	Quiet bool `json:"quiet,omitempty"`
}

func signInPath(dir string) string { return filepath.Join(dir, "signin.json") }

func loadSignIn(dir string) (signInRecord, bool) {
	var rec signInRecord
	b, err := os.ReadFile(signInPath(dir))
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return signInRecord{}, false
	}
	return rec, true
}

// signInFileMu makes one change of a record whole: the helper's events and
// the start that waits for it both write it.
var signInFileMu sync.Mutex

func updateSignIn(dir string, edit func(rec *signInRecord)) {
	signInFileMu.Lock()
	defer signInFileMu.Unlock()
	rec, _ := loadSignIn(dir)
	edit(&rec)
	b, _ := json.Marshal(rec)
	if err := writeStateFile(signInPath(dir), b); err != nil {
		log.Printf("vpn sign-in: keep the state of %s: %v", rec.Name, err)
	}
}

// vpnLogin is what the profile says about signing in.
type vpnLogin struct{ kind, login, server, device string }

func vpnLoginOf(row *store.NetworkProfile) vpnLogin {
	var c struct {
		Login         string `json:"login"`
		ManagementURL string `json:"management_url"`
		ControlURL    string `json:"control_url"`
		Hostname      string `json:"hostname"`
		SetupKey      string `json:"setup_key_credential_id"`
		AuthKey       string `json:"auth_key_credential_id"`
	}
	_ = json.Unmarshal([]byte(row.ConfigJSON), &c)
	l := vpnLogin{kind: parsePolicy(row.ConfigJSON).Kind, login: c.Login, server: c.ManagementURL}
	if c.Login == "" && c.SetupKey == "" && c.AuthKey == "" {
		// A browser profile saved by an app from before there was one, which
		// drops the field: a profile with a key names its credential.
		l.login = loginBrowser
	}
	if l.kind == kindTailscale {
		l.server, l.device = c.ControlURL, c.Hostname
		if l.device == "" {
			l.device = defaultTailscaleHostname()
		}
	}
	return l
}

func vpnSignInFor(row *store.NetworkProfile) *VPNSignIn {
	l := vpnLoginOf(row)
	if l.login != loginBrowser {
		return nil
	}
	rec, ok := loadSignIn(vpnStateDir(l.kind, row.ID))
	return signInNow(rec, ok && rec.Server == l.server, time.Now())
}

// signInNeeded reports whether starting the profile's VPN would open the
// sign-in page.
func (a *App) signInNeeded(row *store.NetworkProfile) bool {
	s := vpnSignInFor(row)
	return s != nil && !s.SignedIn && a.nbman.Get(row.ID) == nil
}

func signInNow(rec signInRecord, ok bool, now time.Time) *VPNSignIn {
	if !ok || rec.Pending {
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
func armSignInWarning(id string, in time.Duration, fn func(self *time.Timer)) {
	armSignInWarningAfter(id, nil, in, fn)
}

// armSignInWarningAfter is armSignInWarning for the callback of a timer (its
// self): it does nothing once a newer one took that timer's place.
func armSignInWarningAfter(id string, self *time.Timer, in time.Duration, fn func(self *time.Timer)) {
	signInWarn.Lock()
	defer signInWarn.Unlock()
	if self != nil && signInWarn.m[id] != self {
		return
	}
	if t := signInWarn.m[id]; t != nil {
		t.Stop()
		delete(signInWarn.m, id)
	}
	if fn != nil {
		var t *time.Timer
		t = time.AfterFunc(in, func() {
			signInWarn.Lock()
			mine := signInWarn.m[id] == t
			signInWarn.Unlock()
			if mine { // else replaced while it was about to run
				fn(t)
			}
		})
		signInWarn.m[id] = t
	}
}

// vpnSignInStart is what comes before the helper of a start (Options.Before):
// it takes over from a sign-in that is not this profile's any more, and for a
// browser sign-in checks the plugin and hands it this machine's key. There,
// because another start of the same profile may be waiting for the browser:
// its state is not to be touched.
func (a *App) vpnSignInStart(row *store.NetworkProfile, l vpnLogin, exe string) func() ([]string, error) {
	return func() ([]string, error) {
		// row can be minutes old (a start that waited for another one): an
		// edit since then must not be undone with what it says.
		now, err := a.db.GetNetworkProfile(row.ID)
		if err != nil {
			return nil, err
		}
		if vpnLoginOf(now) != l {
			return nil, fmt.Errorf("the profile was changed meanwhile, connect again")
		}
		if err := a.settleVPNMachine(now); err != nil {
			return nil, fmt.Errorf("take over from the earlier sign-in: %w", err)
		}
		if l.login != loginBrowser {
			return nil, nil
		}
		if err := browserLoginKnown(l.kind, pluginVersion(exe)); err != nil {
			return nil, err
		}
		if dir := vpnStateDir(l.kind, row.ID); l.kind == kindTailscale {
			// Its server knows the device a moment before the plugin does: a
			// start that ends right then leaves one to sign out.
			if _, ok := loadSignIn(dir); !ok {
				updateSignIn(dir, func(rec *signInRecord) {
					*rec = signInRecord{Server: l.server, Name: now.Name, Device: l.device, Pending: true}
				})
			}
		}
		if l.kind == kindNetbird {
			key, err := loadVPNIdentity(netbirdStateDir(row.ID))
			switch {
			case errors.Is(err, errIdentitySealed):
				// It will not open later either: this machine signs in anew.
				log.Printf("vpn sign-in: %s: %v, a new sign-in is needed", row.Name, err)
				if _, ok := loadSignIn(netbirdStateDir(row.ID)); ok {
					a.signInNotice(row.ID, fmt.Sprintf("VPN profile %s: this computer's NetBird key no longer opens, so it signs in as a new device. The old one can be removed in the NetBird console.", row.Name))
				}
			case err != nil:
				return nil, err
			case key != "":
				return []string{"SSHTOOL_NB_IDENTITY=" + key}, nil
			}
		}
		return nil, nil
	}
}

// browserLoginOptions takes what the helper reports about a browser sign-in.
func (a *App) browserLoginOptions(row *store.NetworkProfile, l vpnLogin, opts *tunnelhelper.Options) {
	id, name, dir := row.ID, row.Name, vpnStateDir(l.kind, row.ID)
	opts.ReadyTimeout = browserLoginReady
	// The end of this very sign-in can be read before OnReady runs.
	var over atomic.Bool
	opts.OnReady = func() {
		if !over.Load() {
			signedIn(row, l)
		}
	}
	// A page was shown in this run: the sign-in is a new one.
	var asked atomic.Bool
	if open := opts.OnOpenURL; open != nil {
		opts.OnOpenURL = func(u string) { asked.Store(true); open(u) }
	}
	opts.OnIdentity = func(key string) {
		// The key comes before it is registered: a start that ends right
		// then can leave a device, and only this key signs it out.
		updateSignIn(dir, func(rec *signInRecord) {
			*rec = signInRecord{Server: l.server, Name: name, Device: l.device, Pending: true}
		})
		if err := saveVPNIdentity(dir, key); err != nil {
			log.Printf("vpn sign-in: keep the identity of %s: %v", name, err)
			a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in could not be saved (%v), the next start asks for it again.", name, err))
		}
	}
	opts.OnLogin = func(s tunnelhelper.LoginState) {
		over.Store(s.Expired)
		updateSignIn(dir, func(rec *signInRecord) {
			rec.Server, rec.Name, rec.Device = l.server, name, l.device
			rec.Expired, rec.Pending = s.Expired, false
			if !s.Expired { // the end says only that; the date stays
				rec.Expires = s.Expires
			}
		})
		if s.Expired {
			armSignInWarning(id, 0, nil)
			a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in has ended and the tunnel is down. Connect it to sign in again.", name))
		} else {
			a.warnSignInEnds(id, name, s.Expires, asked.Load(), time.Now())
		}
		EventsEmit("network_tunnel_changed", id)
	}
}

// signedIn records a start that came up: that alone means this machine is
// signed in. The helper reports the end separately, a little later or (a
// sign-in without one) not at all.
func signedIn(row *store.NetworkProfile, l vpnLogin) {
	updateSignIn(vpnStateDir(l.kind, row.ID), func(rec *signInRecord) {
		if rec.Expired || rec.Expires > 0 && rec.Expires <= time.Now().Unix() {
			rec.Expires, rec.Expired = 0, false
		}
		rec.Server, rec.Name, rec.Device, rec.Pending = l.server, row.Name, l.device, false
	})
}

// signInWarnCheck is the longest the notice's timer sleeps: timers stand
// still while the computer does, the sign-in's end does not.
const signInWarnCheck = time.Minute

// warnSignInEnds schedules the notice before a running tunnel's sign-in ends.
// One made just now (fresh) that is shorter than that warning is not
// announced: it would be told the moment it began. An older one is, at once.
func (a *App) warnSignInEnds(id, name string, expires int64, fresh bool, now time.Time) {
	if expires == 0 || fresh && expires-now.Unix() <= int64(signInWarnBefore/time.Second) {
		armSignInWarning(id, 0, nil)
		return
	}
	a.armSignInCheck(id, name, expires, nil, now)
}

func (a *App) armSignInCheck(id, name string, expires int64, self *time.Timer, now time.Time) {
	armSignInWarningAfter(id, self, signInCheckIn(expires, now), func(self *time.Timer) {
		now := time.Now()
		switch {
		case a.nbman.Get(id) == nil || now.Unix() >= expires:
			armSignInWarningAfter(id, self, 0, nil)
		case signInCheckIn(expires, now) > 0:
			a.armSignInCheck(id, name, expires, self, now)
		default:
			armSignInWarningAfter(id, self, 0, nil)
			a.signInNotice(id, fmt.Sprintf("VPN profile %s: this computer's sign-in ends at %s and the tunnel goes down with it. Renew it on the profile (Renew sign-in).",
				name, time.Unix(expires, 0).Format("15:04")))
		}
	})
}

// signInCheckIn is how long until the notice is due or has to be looked at
// again, by the wall clock; 0 = due.
func signInCheckIn(expires int64, now time.Time) time.Duration {
	left := time.Duration(expires-now.Unix())*time.Second - signInWarnBefore
	return min(max(left, 0), signInWarnCheck)
}

func (a *App) signInNotice(id, msg string) {
	log.Printf("vpn sign-in: %s", msg)
	EventsEmit("network_notice", map[string]string{"level": "warn", "profile_id": id, "message": msg}) // id "" = no profile to open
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
	// The login page can take longer than the idle stop allows.
	hold := "signin:" + uuid.NewString()
	a.wgAcquireFor(id, hold, "the sign-in in the browser")
	defer a.wgRelease(hold)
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
	release := a.nbman.Block(id)
	defer release()          // a Connect meanwhile would take up what goes now
	a.NetworkProfileStop(id) // holds background starts too: one would sign in again
	kind := parsePolicy(row.ConfigJSON).Kind
	vpnStateMu.Lock()
	left, err := leaveVPNState(kind, id)
	vpnStateMu.Unlock()
	if err != nil {
		return fmt.Errorf("remove this computer's sign-in: %w", err)
	}
	release() // moved aside: a new sign-in need not wait for the server
	again := false
	if left != nil {
		again, err = left.signOut()
	}
	a.recordAudit("network.profile.signout", id, map[string]string{"name": row.Name})
	EventsEmit("network_tunnel_changed", id)
	if err != nil {
		return fmt.Errorf("signed out on this computer, but the device is still in the network: %w. %s", err, leftAdvice(kind, again))
	}
	return nil
}

// leftVPNState is a state directory no profile uses any more, moved aside so
// that a new sign-in of the same profile can start at once.
type leftVPNState struct {
	kind, dir string
	rec       signInRecord
}

// Quiet in the record: it is not known that this machine ever joined, so a
// sign-out that fails is not worth a message.

// leftBusy holds the directories whose sign-out this run has in hand, so the
// sweep at the start does not do one twice.
var leftBusy sync.Map

const leftSuffix = ".left-"

// leaveVPNState takes a profile's state out of use. nil when this machine
// did not join in the browser: then there is nothing to sign out, and the
// directory is simply removed.
func leaveVPNState(kind, id string) (*leftVPNState, error) {
	dir := vpnStateDir(kind, id)
	armSignInWarning(id, 0, nil)
	rec, ok := loadSignIn(dir)
	if !ok {
		return nil, os.RemoveAll(dir)
	}
	return moveVPNState(kind, dir, rec)
}

func moveVPNState(kind, dir string, rec signInRecord) (*leftVPNState, error) {
	aside := dir + leftSuffix + strconv.FormatInt(time.Now().UnixNano(), 36)
	leftBusy.Store(aside, true)
	if err := os.Rename(dir, aside); err != nil {
		leftBusy.Delete(aside)
		return nil, err
	}
	if rec.Quiet { // the others have it; this one is for the next start to find
		updateSignIn(aside, func(r *signInRecord) { *r = rec })
	}
	return &leftVPNState{kind: kind, dir: aside, rec: rec}, nil
}

// errCannotSignOut marks a sign-out that will not work later either.
var errCannotSignOut = errors.New("")

// leftAdvice is what becomes of a device whose sign-out failed.
func leftAdvice(kind string, again bool) string {
	if !again {
		return fmt.Sprintf("It can be removed in the %s console.", pluginKindTitles[kind])
	}
	return "The app tries again the next time it starts."
}

// leftKeep is how long a sign-out that fails is tried again at each start.
const leftKeep = 30 * 24 * time.Hour

// leftSince is when a state directory was moved aside, by its name.
func leftSince(dir string) time.Time {
	_, at, _ := strings.Cut(filepath.Base(dir), leftSuffix)
	n, err := strconv.ParseInt(at, 36, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// signOut takes the machine off the network and removes the state. That stays
// when the server could not be told for a reason that may pass: it holds the
// only key that can, and the next start tries again.
// again reports whether it is kept for that.
func (l *leftVPNState) signOut() (again bool, err error) {
	defer leftBusy.Delete(l.dir)
	err = helperSignOut(l.kind, l.dir, l.rec)
	if err != nil && !errors.Is(err, errCannotSignOut) && time.Since(leftSince(l.dir)) < leftKeep {
		updateSignIn(l.dir, func(r *signInRecord) { *r = l.rec; r.Told = true })
		return true, err
	}
	if rerr := os.RemoveAll(l.dir); rerr != nil {
		log.Printf("vpn sign-in: remove the old state of %s: %v", l.rec.Name, rerr)
	}
	return false, err
}

// signOutLater is signOut in the background, for what must not wait for a
// server (a delete, a start). A failure is told: nobody else knows of the
// device then.
func (a *App) signOutLater(l *leftVPNState) {
	go func() {
		again, err := l.signOut()
		// Given up for good is told also when an earlier failure was.
		if err != nil && (l.rec.Quiet || l.rec.Pending || l.rec.Told && again) {
			log.Printf("vpn sign-in: sign out of the old state of %s: %v", l.rec.Name, err)
		} else if err != nil {
			a.signInNotice("", fmt.Sprintf("VPN profile %s: this computer is still a device of %s: %v. %s",
				l.rec.Name, serverTitle(l.rec.Server), err, leftAdvice(l.kind, again)))
		}
	}()
}

func serverTitle(server string) string {
	if server == "" {
		return "its network"
	}
	return server
}

// vpnStateMu serialises what moves a profile's state directory: a start that
// takes over from an earlier sign-in, and an edit, a delete or a pull that
// retires one.
var vpnStateMu sync.Mutex

// retireVPNMachine ends this machine's use of a profile's network.
func (a *App) retireVPNMachine(kind, id string) error {
	vpnStateMu.Lock()
	defer vpnStateMu.Unlock()
	return a.retireLocked(kind, id)
}

func (a *App) retireLocked(kind, id string) error {
	left, err := leaveVPNState(kind, id)
	if err != nil {
		log.Printf("vpn sign-in: take the state of profile %s out of use: %v", id, err)
		return err
	}
	if left != nil {
		a.signOutLater(left)
	}
	return nil
}

// settleIdleVPN is settleVPNMachine outside a start. A start under way has
// done it for itself, and its state is not to be touched.
func (a *App) settleIdleVPN(row *store.NetworkProfile) {
	vpnStateMu.Lock()
	defer vpnStateMu.Unlock()
	// As it is now: the caller's copy can be from before another edit.
	now, err := a.db.GetNetworkProfile(row.ID)
	if err == nil && !a.nbman.Active(row.ID) {
		_ = a.settleLocked(now) // logged; the next start stops on it
	}
}

// settleVPNMachine retires a sign-in that is not this profile's any more:
// another server, or a key instead of the browser. Checked at every start
// too, for the change may have come from another computer.
func (a *App) settleVPNMachine(row *store.NetworkProfile) error {
	vpnStateMu.Lock()
	defer vpnStateMu.Unlock()
	return a.settleLocked(row)
}

func (a *App) settleLocked(row *store.NetworkProfile) error {
	l := vpnLoginOf(row)
	dir := vpnStateDir(l.kind, row.ID)
	rec, ok := loadSignIn(dir)
	switch {
	case ok && (l.login != loginBrowser || rec.Server != l.server):
		return a.retireLocked(l.kind, row.ID)
	case !ok && l.login == loginBrowser && l.kind == kindTailscale:
		// A node an auth key joined (or a sign-in nobody finished): Tailscale
		// would go on with it, and the user never sign in.
		if _, err := os.Stat(dir); err != nil {
			return nil
		}
		left, err := moveVPNState(l.kind, dir, signInRecord{Server: l.server, Name: row.Name, Device: l.device, Quiet: true})
		if err != nil {
			log.Printf("vpn sign-in: take the old state of %s out of use: %v", row.Name, err)
			return err
		}
		a.signOutLater(left)
	}
	return nil
}

// sweepVPNMachines signs this machine out of what another computer changed and
// a pull brought here: profiles that are gone, and ones with another server or
// way of signing in, which may never be connected here again. starting also finishes sign-outs the
// last run did not get to.
func (a *App) sweepVPNMachines(starting bool) {
	rows, err := a.db.ListNetworkProfiles()
	if err != nil {
		return
	}
	for i := range rows {
		// A tunnel that is up or starting is settled at its next start.
		if k := parsePolicy(rows[i].ConfigJSON).Kind; k == kindNetbird || k == kindTailscale {
			a.settleIdleVPN(&rows[i])
		}
	}
	for _, kind := range []string{kindNetbird, kindTailscale} {
		base := filepath.Dir(vpnStateDir(kind, "x"))
		entries, _ := os.ReadDir(base)
		for _, e := range entries {
			id, _, isLeft := strings.Cut(e.Name(), leftSuffix)
			dir := filepath.Join(base, e.Name())
			rec, ok := loadSignIn(dir)
			switch {
			case !ok:
			case isLeft && starting:
				if _, busy := leftBusy.LoadOrStore(dir, true); busy {
					continue
				}
				a.signOutLater(&leftVPNState{kind: kind, dir: dir, rec: rec})
			case !isLeft && a.profileGone(id):
				a.nbman.Stop(id)
				_ = a.retireVPNMachine(kind, id) // logged, and found again next time
			}
		}
	}
}

// profileGone asks the database now, not a list read a moment ago: a profile
// made meanwhile may be signing in already.
func (a *App) profileGone(id string) bool {
	rows, err := a.db.ListNetworkProfiles()
	return err == nil && !slices.ContainsFunc(rows, func(r store.NetworkProfile) bool { return r.ID == id })
}

// helperSignOut runs the plugin once to take this machine off the network.
func helperSignOut(kind, dir string, rec signInRecord) error {
	exe, ok := pluginPath(kind)
	if !ok {
		return fmt.Errorf("the %s plugin is not installed", pluginKindTitles[kind])
	}
	if err := browserLoginKnown(kind, pluginVersion(exe)); err != nil {
		return err
	}
	args := []string{"--logout", "--state-dir", dir}
	var env []string
	serverFlag := "--control"
	if kind == kindNetbird {
		serverFlag = "--management"
		key, err := loadVPNIdentity(dir)
		if errors.Is(err, errIdentitySealed) {
			return fmt.Errorf("%w%w", err, errCannotSignOut)
		}
		if err != nil {
			return err
		}
		if key == "" {
			return fmt.Errorf("this computer's identity is missing%w", errCannotSignOut)
		}
		env = []string{"SSHTOOL_NB_IDENTITY=" + key}
	}
	if rec.Server != "" {
		args = append(args, serverFlag, rec.Server)
	}
	if kind == kindTailscale && rec.Device != "" {
		args = append(args, "--hostname", rec.Device)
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
		var ev struct {
			Event, Error string
			Final        bool
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Event == "error" && ev.Error != "" {
			if ev.Final {
				return fmt.Errorf("%s%w", ev.Error, errCannotSignOut)
			}
			return errors.New(ev.Error)
		}
	}
	return err
}
