package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"

	sshlayer "ssh-tool/internal/ssh"
)

// Login hold: a VPN login that something in the background started on its
// own and that did not finish is not tried again by the next background
// try. Background starts are the app proxy's clients (DBeaver retrying
// through the profile's proxy after the machine woke up), the Kafka and
// Database tabs that reach their host over the connection's SSH (the Kafka
// client refreshes metadata every few seconds and connects again after each
// failure) and the reconnects of a kept-up tunnel. Each try is a new login:
// with a typed one-time code a new prompt, with a push second factor (Duo) a
// new push on the user's phone. Unanswered, the prompt times out, the helper
// exits and the next try starts it all over, a prompt every couple of
// minutes for as long as nobody is at the machine (hundreds over a night).
// Held, background starts through the profile fail at once until the tunnel
// comes up some other way: Connect on the profile, or a connection the user
// opens in the app. Only background starts check the hold; whatever the
// user starts goes ahead and, once the tunnel is up, lifts it.
var loginHolds = struct {
	sync.Mutex
	m map[string]*loginHold
	// ups counts successful starts per profile: a background start that
	// failed while a newer one succeeded must not hold the profile.
	ups   map[string]uint64
	start map[string]*sync.Mutex
}{m: map[string]*loginHold{}, ups: map[string]uint64{}, start: map[string]*sync.Mutex{}}

type loginHold struct {
	byUser   bool // disconnected by hand, not a login that did not finish
	since    time.Time
	refused  int
	lastNote time.Time
}

var errLoginHeld = errors.New("VPN login needed: the last login started in the background did not finish; Connect the profile to log in")

// errStoppedByUser: Disconnect means it. A database tab that reconnects every
// few seconds brought the VPN back before the user had looked away.
var errStoppedByUser error = stoppedVPN{}

type stoppedVPN struct{}

func (stoppedVPN) Error() string {
	return "the VPN is disconnected and stays so until you connect it, or open a connection that uses it"
}
func (stoppedVPN) Is(target error) bool { return target == errLoginHeld }

// RetryAfter: see internal/bitwarden's notTried.
func (stoppedVPN) RetryAfter() (time.Duration, bool) { return 0, true }

// afterDropKey marks a session that comes back on its own after a drop: it may
// ask for a login, but not bring back a VPN the user disconnected.
type afterDropKey struct{}

func withAfterDrop(ctx context.Context) context.Context {
	return context.WithValue(ctx, afterDropKey{}, true)
}

type backgroundStartKey struct{}

// withBackgroundStart marks a dial nobody is waiting on at the screen (a
// proxy client, a Kafka or Database tab's own reconnect, a tunnel's retry),
// so a tunnel it needs is started under the hold and its jump hosts do not
// ask for a login.
func withBackgroundStart(ctx context.Context) context.Context {
	return sshlayer.WithoutPrompts(context.WithValue(ctx, backgroundStartKey{}, true))
}

// isBackgroundStart reports whether ctx carries withBackgroundStart.
func isBackgroundStart(ctx context.Context) bool {
	on, _ := ctx.Value(backgroundStartKey{}).(bool)
	return on
}

// nobodyAsked is the time of a start that comes on its own: older than any
// Disconnect, so it never undoes one.
var nobodyAsked time.Time

// ensureTunnelCtx is ensureTunnel, held when ctx is a background start.
func (a *App) ensureTunnelCtx(ctx context.Context, row *store.NetworkProfile) (tunnelDialer, error) {
	if isBackgroundStart(ctx) {
		return a.ensureTunnelInBackground(ctx, row)
	}
	if ctx.Value(afterDropKey{}) != nil {
		if err := a.vpnByHand(row); err != nil {
			return nil, err
		}
		if stoppedByUser(row.ID) { // it may still run: Disconnect is taking it down
			return nil, errStoppedByUser
		}
		if err := a.mayStartVPN(ctx, row); err != nil {
			return nil, err
		}
		return a.ensureTunnelSince(row, nobodyAsked)
	}
	if err := a.mayStartVPN(ctx, row); err != nil {
		return nil, err
	}
	a.nbman.ShowLoginPage(row.ID) // the user asks again: its tab may be gone
	return a.ensureTunnelSince(row, askedForVPN(ctx, row.ID))
}

// askedForVPN is when the user last asked for what ctx dials: the start of a
// run, whose later hosts do not undo a Disconnect made meanwhile, or their yes
// to the question about this VPN.
func askedForVPN(ctx context.Context, id string) time.Time {
	at, ok := sshlayer.AskedAt(ctx)
	if !ok {
		return time.Now()
	}
	vpnAsks.Lock()
	defer vpnAsks.Unlock()
	if yes := vpnAsks.yes[id]; yes.After(at) {
		return yes
	}
	return at
}

// ensureTunnelInBackground starts a profile's tunnel for a background
// start. One background start per profile at a time, so the hold a failed
// login sets is in place before the next try looks (concurrent tries wait
// here, as they would on the pending start).
func (a *App) ensureTunnelInBackground(ctx context.Context, row *store.NetworkProfile) (tunnelDialer, error) {
	if a.tunnelStatus(row.ID).Running && !stoppedByUser(row.ID) {
		return a.ensureTunnelSince(row, nobodyAsked)
	}
	if err := a.vpnByHand(row); err != nil {
		return nil, err
	}
	// The question before the lock: waiting for that has no Cancel.
	if !onHold(row.ID) {
		if err := a.mayStartVPN(withBackgroundStart(ctx), row); err != nil {
			return nil, err
		}
	}
	loginHolds.Lock()
	mu := loginHolds.start[row.ID]
	if mu == nil {
		mu = &sync.Mutex{}
		loginHolds.start[row.ID] = mu
	}
	loginHolds.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if byUser := stoppedByUser(row.ID); (byUser || !a.tunnelStatus(row.ID).Running) && a.loginHeld(row.ID, row.Name) {
		if byUser {
			return nil, errStoppedByUser
		}
		return nil, errLoginHeld
	}
	if err := a.mayStartVPN(withBackgroundStart(ctx), row); err != nil {
		return nil, err
	}
	gen := loginUps(row.ID)
	t, err := a.ensureTunnelSince(row, nobodyAsked)
	if err != nil {
		a.holdAfterLogin(row.ID, row.Name, err, gen)
	}
	return t, err
}

func loginUps(id string) uint64 {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	return loginHolds.ups[id]
}

// holdStopped keeps background starts from bringing back a VPN the user
// disconnected.
func holdStopped(id string) {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	loginHolds.m[id] = &loginHold{byUser: true, since: time.Now(), lastNote: time.Now()}
}

// onHold: background starts are refused, for whichever reason.
func onHold(id string) bool {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	return loginHolds.m[id] != nil
}

func stoppedByUser(id string) bool {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	h := loginHolds.m[id]
	return h != nil && h.byUser
}

// stoppedSince: disconnected by hand after asked.
func stoppedSince(id string, asked time.Time) bool {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	h := loginHolds.m[id]
	return h != nil && h.byUser && h.since.After(asked)
}

// liftStopped is for what the user opens on a VPN they disconnected, when the
// dials that follow are not theirs one by one (a browser's). A Disconnect after
// asked stays.
func liftStopped(id string, asked time.Time) {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	if h := loginHolds.m[id]; h != nil && h.byUser && !h.since.After(asked) {
		delete(loginHolds.m, id)
	}
}

// comesBackOnItsOwn: nobody asked for this dial just now.
func comesBackOnItsOwn(ctx context.Context) bool {
	return isBackgroundStart(ctx) || ctx.Value(afterDropKey{}) != nil
}

// loginHeld reports whether background starts of the profile's tunnel are held,
// counting the refusal for the log.
func (a *App) loginHeld(id, name string) bool {
	loginHolds.Lock()
	defer loginHolds.Unlock()
	h := loginHolds.m[id]
	if h == nil {
		return false
	}
	h.refused++
	if time.Since(h.lastNote) >= time.Minute {
		h.lastNote = time.Now()
		what := "VPN login needed"
		if h.byUser {
			what = "VPN disconnected by hand"
		}
		log.Printf("network: %q: %s, %d background connection(s) refused since %s; Connect the profile to use it", name, what, h.refused, h.since.Format("15:04:05"))
	}
	return true
}

// holdAfterLogin puts the profile on hold when err is a login that did not
// finish and no start succeeded since gen, and tells the user once.
func (a *App) holdAfterLogin(id, name string, err error, gen uint64) {
	var le *tunnelhelper.LoginError
	if !errors.As(err, &le) {
		return
	}
	loginHolds.Lock()
	if loginHolds.ups[id] != gen {
		loginHolds.Unlock()
		return
	}
	_, already := loginHolds.m[id]
	if !already {
		loginHolds.m[id] = &loginHold{since: time.Now(), lastNote: time.Now()}
	}
	loginHolds.Unlock()
	if already {
		return
	}
	log.Printf("network: %q: a VPN login started in the background did not finish (%v); no new background login until the profile is connected again", name, err)
	msg := fmt.Sprintf("VPN %s: the login did not finish. Background connections through it (app proxy, Kafka and Database tabs, tunnel reconnects) wait until you press Connect on the profile.", name)
	EventsEmit("forward_notice", map[string]string{"level": "err", "message": msg})
	a.SendPromptNotification(notifyPrompt, "VPN login needed", msg)
	EventsEmit("network_tunnel_changed", id)
}

// tunnelStarted records a successful start and lifts the hold.
func tunnelStarted(id string) { tunnelStartedSince(id, time.Now()) }

// tunnelStartedSince is false, and leaves the hold, when the user disconnected
// the VPN after asked: then this start is not one to keep.
func tunnelStartedSince(id string, asked time.Time) bool {
	loginHolds.Lock()
	h := loginHolds.m[id]
	if h != nil && h.byUser && h.since.After(asked) {
		loginHolds.Unlock()
		return false
	}
	loginHolds.ups[id]++
	delete(loginHolds.m, id)
	loginHolds.Unlock()
	if h != nil {
		log.Printf("network: profile %s is up again, login hold lifted (%d connection(s) refused while held)", id, h.refused)
	}
	return true
}
