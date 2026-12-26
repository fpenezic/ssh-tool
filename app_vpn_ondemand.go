package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// What happens when a connection needs a VPN that is down: by default it is
// connected; "ask" puts the question first, "manual" leaves it to the Connect
// button of the profile.
const (
	onDemandConnect = ""
	onDemandAsk     = "ask"
	onDemandManual  = "manual"
)

var (
	errVPNByHand   = errors.New("connects only by hand")
	errVPNDeclined = errors.New("was not connected: you chose Not now")
	errVPNNoAnswer = errors.New("was not connected: the question was not answered")
)

// vpnLeftDown ends a connect that needed a VPN which is not to be connected
// for it; why is one of the errors above.
type vpnLeftDown struct {
	id   string // of the profile
	name string
	why  error
	held bool
}

func (e *vpnLeftDown) Error() string { return fmt.Sprintf("VPN %q %v", e.name, e.why) }
func (e *vpnLeftDown) Unwrap() error { return e.why }

// RetryAfter: see internal/bitwarden's notTried.
func (e *vpnLeftDown) RetryAfter() (time.Duration, bool) { return 0, true }

// Is: for what comes back on its own it is a VPN on hold, so there is no log
// line for every try and a kept-up tunnel waits for the VPN instead of ending.
func (e *vpnLeftDown) Is(target error) bool { return e.held && target == errLoginHeld }

// waitsForVPN is err for a connect that shared somebody else's try: whether it
// may go on trying depends on who it is, not on who built the jump host.
func waitsForVPN(ctx context.Context, err error) error {
	var e *vpnLeftDown
	if comesBackOnItsOwn(ctx) && errors.As(err, &e) && !e.held {
		return &heldVPN{err}
	}
	return err
}

type heldVPN struct{ error }

func (e *heldVPN) Unwrap() error        { return e.error }
func (e *heldVPN) Is(target error) bool { return target == errLoginHeld }

// mayAskItself: err is the No given to somebody else's try, and ctx began after
// that answer.
func mayAskItself(ctx context.Context, err error) bool {
	var e *vpnLeftDown
	if !errors.As(err, &e) || errors.Is(err, errVPNByHand) || comesBackOnItsOwn(ctx) {
		return false
	}
	_, marked := sshlayer.AskedAt(ctx)
	return marked && !vpnDeclinedFor(ctx, e.id)
}

// together is when the opening of several connections at once began, while any
// is under way (OpenTogether).
var together struct {
	sync.Mutex
	n     int
	since time.Time
}

// OpenTogether tells that the window starts (or is through with) opening
// several connections, one after the other: an answer given meanwhile is about
// all of them.
func (a *App) OpenTogether(begin bool) {
	together.Lock()
	defer together.Unlock()
	switch {
	case begin && (together.n == 0 || time.Since(together.since) > togetherAtMost):
		together.n, together.since = 1, time.Now()
	case begin:
		together.n++
	case together.n > 0:
		together.n--
	}
}

// togetherAtMost: a window that was closed meanwhile never says it is through.
const togetherAtMost = 10 * time.Minute

// askedNow marks ctx as something the user opens now, or with the others of an
// OpenTogether.
func askedNow(ctx context.Context) context.Context {
	together.Lock()
	n, since := together.n, together.since
	together.Unlock()
	if n > 0 && time.Since(since) <= togetherAtMost {
		return sshlayer.AskedSince(ctx, since)
	}
	return sshlayer.AskedNow(ctx)
}

// vpnStaysDown is the reason to end a terminal's reconnects: the VPN it needs
// stays down until the user does something, so more tries change nothing. Not
// when the direct way was tried as well: that one may work a moment later.
func vpnStaysDown(err error) (string, bool) {
	var direct *vpnStartError
	if errors.As(err, &direct) {
		return "", false
	}
	var e *vpnLeftDown
	if errors.As(err, &e) {
		return e.Error(), true
	}
	return errStoppedByUser.Error(), errors.Is(err, errStoppedByUser)
}

// secretStoreDialer is wgDialerFor for a password server behind a VPN. connect
// is the connect that needs the password (Background for a button in the app):
// its requests carry a context of their own, which does not say who asked.
//
// A question comes before the request to serverURL, whose 30 seconds would run
// out while it is read.
func (a *App) secretStoreDialer(connect context.Context, profileID, serverURL string) (sshlayer.ContextDialer, error) {
	if err := a.settleVPN(connect, profileID, serverURL); err != nil {
		return nil, err
	}
	d, err := a.wgDialerForCtx(connect, profileID)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return d(sameAsker(ctx, connect), network, addr)
	}, nil
}

// sameAsker marks ctx as from is marked: opened by the user, or on its own, and
// begun when that connect was.
func sameAsker(ctx, from context.Context) context.Context {
	outer, _ := from.Value(sshlayer.ConnectCtxKey{}).(context.Context)
	if outer == nil && from.Done() != nil {
		outer = from
	}
	if outer != nil { // its Cancel ends a question; without one ctx's own does
		ctx = context.WithValue(ctx, sshlayer.ConnectCtxKey{}, outer)
	}
	if began, ok := sshlayer.AskedAt(from); ok {
		ctx = sshlayer.AskedSince(ctx, began)
	}
	if isBackgroundStart(from) {
		return withBackgroundStart(ctx)
	}
	if comesBackOnItsOwn(from) {
		return withAfterDrop(ctx)
	}
	return ctx
}

// settleVPN puts the question, when there is one, before a request whose own
// timeout would run out while it is read. baseURL is where the request goes.
func (a *App) settleVPN(ctx context.Context, profileID, baseURL string) error {
	if profileID == "" || !a.vpnNeedsAnswer(profileID) {
		return nil
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return err
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	d, err := a.wgDialerForCtx(ctx, profileID)
	if err != nil {
		return fmt.Errorf("network profile: %w", err)
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := d(dctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return err
	}
	return c.Close()
}

// profileEdits keeps two edits of single settings from writing back each other's
// old value.
var profileEdits sync.Mutex

// editProfileConfig changes single keys of a profile's stored config and leaves
// the others, kind included, as they are. edit is false when nothing changed.
func (a *App) editProfileConfig(id string, edit func(m map[string]json.RawMessage) bool) (*store.NetworkProfile, error) {
	profileEdits.Lock()
	defer profileEdits.Unlock()
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("network profile %s not found", id)
	}
	m := map[string]json.RawMessage{}
	if strings.TrimSpace(row.ConfigJSON) != "" {
		if err := json.Unmarshal([]byte(row.ConfigJSON), &m); err != nil {
			return nil, fmt.Errorf("bad config: %w", err)
		}
	}
	if !edit(m) {
		return row, nil
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return a.db.UpdateNetworkProfile(id, row.Name, string(out))
}

// NetworkProfileSetOnDemand sets what happens when something needs the
// profile's VPN while it is down: "", "ask" or "manual".
func (a *App) NetworkProfileSetOnDemand(id, what string) (*NetworkProfileInfo, error) {
	switch what {
	case onDemandConnect, onDemandAsk, onDemandManual:
	default:
		return nil, fmt.Errorf("must be empty, %q or %q", onDemandAsk, onDemandManual)
	}
	updated, err := a.editProfileConfig(id, func(m map[string]json.RawMessage) bool {
		if what == onDemandConnect {
			delete(m, "on_demand")
		} else {
			m["on_demand"], _ = json.Marshal(what)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	a.recordAudit("network.profile.on_demand", id, map[string]string{"on_demand": what})
	EventsEmit("network_tunnel_changed", id)
	info := a.infoFor(*updated)
	return &info, nil
}

// vpnAsk is one question on the screen, shared by everything that needs the
// same VPN meanwhile: a workspace of ten tabs asks once.
type vpnAsk struct {
	done    chan struct{}
	err     error // after done
	waiting int
	cancel  context.CancelFunc
}

var vpnAsks = struct {
	sync.Mutex
	m map[string]*vpnAsk
	// starting counts the starts under way, by hand too, and yes is when the
	// question was last answered with Connect: the VPN is not up yet, but
	// there is nothing left to ask.
	starting map[string]int
	yes      map[string]time.Time
	// no is when it was last answered with Not now, or not at all.
	no map[string]time.Time
}{m: map[string]*vpnAsk{}, starting: map[string]int{}, yes: map[string]time.Time{}, no: map[string]time.Time{}}

// vpnYesHolds covers the moment between the answer and the start.
const vpnYesHolds = 5 * time.Second

// vpnStarting marks a start of the profile's VPN until the returned func runs.
func vpnStarting(id string) func() {
	vpnAsks.Lock()
	vpnAsks.starting[id]++
	vpnAsks.Unlock()
	return func() {
		vpnAsks.Lock()
		defer vpnAsks.Unlock()
		if vpnAsks.starting[id]--; vpnAsks.starting[id] <= 0 {
			delete(vpnAsks.starting, id)
		}
		delete(vpnAsks.yes, id) // it was for this start
	}
}

func vpnSettled(id string) bool {
	vpnAsks.Lock()
	defer vpnAsks.Unlock()
	return vpnAsks.starting[id] > 0 || time.Since(vpnAsks.yes[id]) < vpnYesHolds
}

// mayStartVPN decides, before a connect starts the VPN it needs, whether it
// may. The Connect button does not come through here.
func (a *App) mayStartVPN(ctx context.Context, row *store.NetworkProfile) error {
	if !a.vpnNeedsAnswer(row.ID) {
		return nil
	}
	if err := a.vpnByHand(row); err != nil {
		return err
	}
	if a.quitting() {
		return &vpnLeftDown{id: row.ID, name: row.Name, why: errVPNNoAnswer, held: true}
	}
	return a.askVPN(ctx, row)
}

// vpnNoHolds is how long Not now counts for something that does not say when
// it began (sshlayer.AskedSince).
const vpnNoHolds = 10 * time.Second

// vpnDeclinedFor: the user said Not now after what needs the VPN began, so it
// was about this too.
func vpnDeclinedFor(ctx context.Context, id string) bool {
	vpnAsks.Lock()
	defer vpnAsks.Unlock()
	return vpnDeclinedForLocked(ctx, id)
}

func vpnDeclinedForLocked(ctx context.Context, id string) bool {
	no, ok := vpnAsks.no[id]
	if !ok {
		return false
	}
	began, marked := sshlayer.AskedAt(ctx)
	if !marked {
		began = time.Now().Add(-vpnNoHolds)
	}
	return no.After(began)
}

// vpnByHand refuses a VPN that is down and left to its Connect button.
func (a *App) vpnByHand(row *store.NetworkProfile) error {
	if !a.vpnNeedsAnswer(row.ID) {
		return nil
	}
	if now, err := a.db.GetNetworkProfile(row.ID); err == nil && now != nil && parsePolicy(now.ConfigJSON).OnDemand == onDemandManual {
		return &vpnLeftDown{id: row.ID, name: row.Name, why: errVPNByHand, held: true}
	}
	return nil
}

// vpnNeedsAnswer: the VPN is down, and not to be connected without a word.
func (a *App) vpnNeedsAnswer(id string) bool {
	if vpnSettled(id) || a.tunnelStatus(id).Running {
		return false
	}
	now, err := a.db.GetNetworkProfile(id)
	if err != nil || now == nil {
		return false // the start says what is wrong
	}
	pol := parsePolicy(now.ConfigJSON)
	return pol.OnDemand != onDemandConnect && !pol.Paused
}

func (a *App) askVPN(ctx context.Context, row *store.NetworkProfile) error {
	vpnAsks.Lock()
	// In one step with looking for the question: a No is noted before its
	// question goes.
	if vpnDeclinedForLocked(ctx, row.ID) {
		vpnAsks.Unlock()
		return &vpnLeftDown{id: row.ID, name: row.Name, why: errVPNDeclined, held: comesBackOnItsOwn(ctx)}
	}
	q := vpnAsks.m[row.ID]
	if q == nil {
		qctx, cancel := context.WithCancel(context.Background())
		q = &vpnAsk{done: make(chan struct{}), cancel: cancel}
		vpnAsks.m[row.ID] = q
		go a.runVPNAsk(qctx, q, row, comesBackOnItsOwn(ctx))
	}
	q.waiting++
	vpnAsks.Unlock()
	defer func() {
		vpnAsks.Lock()
		defer vpnAsks.Unlock()
		if q.waiting--; q.waiting == 0 {
			q.cancel() // nobody needs the answer any more
			if vpnAsks.m[row.ID] == q {
				delete(vpnAsks.m, row.ID)
			}
		}
	}()
	select {
	case <-q.done:
		if q.err == nil {
			return nil
		}
		return &vpnLeftDown{id: row.ID, name: row.Name, why: q.err, held: comesBackOnItsOwn(ctx)}
	case <-cancelled(ctx):
		return context.Canceled
	}
}

// cancelled is ctx.Done without its deadline: a connect timeout does not run
// out on somebody reading a question.
func cancelled(ctx context.Context) <-chan struct{} {
	// The connect's own context, under the timeout of one dial: a Cancel after
	// that timeout still counts.
	if outer, ok := ctx.Value(sshlayer.ConnectCtxKey{}).(context.Context); ok && outer != nil {
		ctx = outer
	}
	ch := make(chan struct{})
	context.AfterFunc(ctx, func() {
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			close(ch)
		}
	})
	return ch
}

// runVPNAsk puts the question and waits for the answer, or for the VPN to come
// up (or be paused) another way.
func (a *App) runVPNAsk(ctx context.Context, q *vpnAsk, row *store.NetworkProfile, onItsOwn bool) {
	id, ch := a.registerPrompt()
	defer q.cancel()
	EventsEmit("vpn_prompt", map[string]any{"prompt_id": id, "name": row.Name, "on_its_own": onItsOwn})
	a.RequestAttention()

	wctx, settled := context.WithCancel(ctx)
	defer settled()
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
				if a.quitting() {
					q.cancel()
					return
				}
				if !a.vpnNeedsAnswer(row.ID) || a.vpnByHand(row) != nil {
					settled()
					return
				}
			}
		}
	}()
	r, err := a.waitPrompt(wctx, id, ch)
	a.unregisterPrompt(id) // before anybody goes on
	switch {
	case a.vpnByHand(row) != nil:
		q.err = errVPNByHand // changed in the settings while the question stood
	case err == nil:
		vpnAsks.Lock()
		vpnAsks.yes[row.ID] = time.Now()
		vpnAsks.Unlock()
	case ctx.Err() == nil && wctx.Err() != nil && !r.cancelled:
		// Up, coming up or paused by now: no longer a question.
	case r.cancelled:
		q.err = errVPNDeclined
	default:
		q.err = errVPNNoAnswer
	}
	if q.err != nil && q.err != errVPNByHand && ctx.Err() == nil {
		// Whatever comes back on its own does not ask again, as after a
		// Disconnect; something the user opens does.
		holdStopped(row.ID)
		vpnAsks.Lock()
		vpnAsks.no[row.ID] = time.Now()
		vpnAsks.Unlock()
		log.Printf("network: VPN %q %v", row.Name, q.err)
	}
	vpnAsks.Lock()
	if vpnAsks.m[row.ID] == q {
		delete(vpnAsks.m, row.ID)
	}
	vpnAsks.Unlock()
	close(q.done)
}
