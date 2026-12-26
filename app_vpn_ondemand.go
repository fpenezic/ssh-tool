package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
	// errVPNByHand and errVPNDeclined end the connect that needed the VPN.
	errVPNByHand   error = vpnByHandErr{}
	errVPNDeclined       = errors.New("was not connected: you chose Not now")
	errVPNNoAnswer       = errors.New("was not connected: the question was not answered")
)

type vpnByHandErr struct{}

func (vpnByHandErr) Error() string { return "connects only by hand" }

// Is: for whatever comes back on its own it is a VPN on hold (no log line for
// every try, a retry later is fine).
func (vpnByHandErr) Is(target error) bool { return target == errLoginHeld }

// NetworkProfileSetOnDemand sets what happens when something needs the
// profile's VPN while it is down: "", "ask" or "manual".
func (a *App) NetworkProfileSetOnDemand(id, what string) (*NetworkProfileInfo, error) {
	switch what {
	case onDemandConnect, onDemandAsk, onDemandManual:
	default:
		return nil, fmt.Errorf("must be empty, %q or %q", onDemandAsk, onDemandManual)
	}
	row, err := a.db.GetNetworkProfile(id)
	if err != nil {
		return nil, err
	}
	m := map[string]json.RawMessage{}
	if strings.TrimSpace(row.ConfigJSON) != "" {
		if err := json.Unmarshal([]byte(row.ConfigJSON), &m); err != nil {
			return nil, fmt.Errorf("bad config: %w", err)
		}
	}
	if what == onDemandConnect {
		delete(m, "on_demand")
	} else {
		m["on_demand"], _ = json.Marshal(what)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	updated, err := a.db.UpdateNetworkProfile(id, row.Name, string(out))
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
}{m: map[string]*vpnAsk{}, starting: map[string]int{}, yes: map[string]time.Time{}}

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
	return a.askVPN(ctx, row)
}

// vpnByHand refuses a VPN that is down and left to its Connect button.
func (a *App) vpnByHand(row *store.NetworkProfile) error {
	if !a.vpnNeedsAnswer(row.ID) {
		return nil
	}
	if now, err := a.db.GetNetworkProfile(row.ID); err == nil && now != nil && parsePolicy(now.ConfigJSON).OnDemand == onDemandManual {
		return fmt.Errorf("VPN %q %w", row.Name, errVPNByHand)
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
		return q.err
	case <-cancelled(ctx):
		return ctx.Err()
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
				if !a.vpnNeedsAnswer(row.ID) {
					settled()
					return
				}
			}
		}
	}()
	r, err := a.waitPrompt(wctx, id, ch)
	a.unregisterPrompt(id) // before anybody goes on
	switch {
	case err == nil:
		vpnAsks.Lock()
		vpnAsks.yes[row.ID] = time.Now()
		vpnAsks.Unlock()
	case ctx.Err() == nil && wctx.Err() != nil && !r.cancelled:
		// Up, coming up or paused by now: no longer a question.
	case r.cancelled:
		q.err = fmt.Errorf("VPN %q %w", row.Name, errVPNDeclined)
	default:
		q.err = fmt.Errorf("VPN %q %w", row.Name, errVPNNoAnswer)
	}
	if q.err != nil && ctx.Err() == nil {
		// Whatever comes back on its own does not ask again, as after a
		// Disconnect; something the user opens does.
		holdStopped(row.ID)
		log.Printf("network: %v", q.err)
	}
	vpnAsks.Lock()
	if vpnAsks.m[row.ID] == q {
		delete(vpnAsks.m, row.ID)
	}
	vpnAsks.Unlock()
	close(q.done)
}
