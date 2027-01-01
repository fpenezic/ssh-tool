package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

// vpnAskApp has one profile that asks, or that stays down.
func vpnAskApp(t *testing.T, what string) (*App, *store.NetworkProfile) {
	t.Helper()
	a := newDbTestApp(t)
	a.ctx = context.Background()
	a.pendingAuthPrompts = map[string]chan authPromptReply{}
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	row, err := a.db.CreateNetworkProfile("office", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.NetworkProfileSetOnDemand(row.ID, what); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tunnelStarted(row.ID) })
	return a, row
}

// question waits for the one question on the screen and returns its id.
func question(t *testing.T, a *App) string {
	t.Helper()
	for range 400 {
		a.pendingAuthPromptsMu.Lock()
		n := len(a.pendingAuthPrompts)
		for id := range a.pendingAuthPrompts {
			a.pendingAuthPromptsMu.Unlock()
			if n != 1 {
				t.Fatalf("%d questions", n)
			}
			return id
		}
		a.pendingAuthPromptsMu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no question")
	return ""
}

func soon(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
		return nil
	}
}

func TestVPNByHandStaysDown(t *testing.T) {
	a, row := vpnAskApp(t, onDemandManual)
	holdStopped(row.ID) // disconnected before: the reason stays the setting
	for name, ctx := range map[string]context.Context{"opened": context.Background(), "background": withBackgroundStart(context.Background()), "after a drop": withAfterDrop(context.Background())} {
		if _, err := a.ensureTunnelCtx(ctx, row); !errors.Is(err, errVPNByHand) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := a.ensureTunnel(row); errors.Is(err, errVPNByHand) {
		t.Error("the Connect button is refused")
	}
	// An edit of the profile keeps the choice.
	if got := parsePolicy(carryIdleStop(`{"on_demand":"manual"}`, `{"mode":"auto"}`)).OnDemand; got != onDemandManual {
		t.Errorf("lost by an edit: %q", got)
	}
	if _, err := a.NetworkProfileSetOnDemand(row.ID, "sometimes"); err == nil {
		t.Error("took an unknown choice")
	}
}

// Several that need the VPN get one question and one answer.
func TestVPNAsksOnce(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	ask := func(ctx context.Context) <-chan error {
		ch := make(chan error, 1)
		go func() { ch <- a.mayStartVPN(ctx, row) }()
		return ch
	}
	one := ask(context.Background())
	id := question(t, a)
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	two := ask(short) // its connect timeout does not run out on the question
	time.Sleep(60 * time.Millisecond)
	if question(t, a) != id {
		t.Fatal("asked again")
	}
	if err := a.SshRespondAuthPrompt(id, []string{"yes"}, false); err != nil {
		t.Fatal(err)
	}
	if e1, e2 := soon(t, one), soon(t, two); e1 != nil || e2 != nil {
		t.Fatalf("answered Connect: %v, %v", e1, e2)
	}
	if err := soon(t, ask(context.Background())); err != nil {
		t.Fatalf("right after the answer: %v", err)
	}
	vpnStarting(row.ID)() // the start came and failed

	connect := sshlayer.AskedNow(context.Background())
	no := ask(connect)
	if err := a.SshRespondAuthPrompt(question(t, a), nil, true); err != nil {
		t.Fatal(err)
	}
	if err := soon(t, no); !errors.Is(err, errVPNDeclined) || tunnelRetryable(err) {
		t.Fatalf("answered Not now: %v", err)
	}
	// The same connect needs it again: for the host, after a password server.
	if err := a.mayStartVPN(sameAsker(context.Background(), connect), row); !errors.Is(err, errVPNDeclined) {
		t.Fatalf("one connect, a second question: %v", err)
	}
	// What comes back on its own does not ask again, what is opened does.
	if _, err := a.ensureTunnelCtx(withBackgroundStart(context.Background()), row); !errors.Is(err, errStoppedByUser) {
		t.Fatalf("background after Not now: %v", err)
	}
	// A password read, say, that does not say when it began, is taken to belong
	// to it; what is opened now is not.
	if err := a.mayStartVPN(context.Background(), row); !errors.Is(err, errVPNDeclined) {
		t.Fatalf("right after Not now: %v", err)
	}
	outer, stop := context.WithCancel(sshlayer.AskedNow(context.Background()))
	ctx, cancel2 := context.WithTimeout(context.WithValue(outer, sshlayer.ConnectCtxKey{}, outer), 10*time.Millisecond)
	defer cancel2()
	again := ask(ctx)
	question(t, a)
	<-ctx.Done() // the dial's own timeout, which alone changes nothing
	stop()       // the connect is cancelled: the question goes
	if err := soon(t, again); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	for range 400 {
		a.pendingAuthPromptsMu.Lock()
		n := len(a.pendingAuthPrompts)
		a.pendingAuthPromptsMu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the question of a cancelled connect stays")
}

// The question goes when it is settled another way.
func TestVPNQuestionSettledElsewhere(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	ch := make(chan error, 1)
	go func() { ch <- a.mayStartVPN(context.Background(), row) }()
	question(t, a)
	done := vpnStarting(row.ID) // Connect on the profile
	defer done()
	if err := soon(t, ch); err != nil {
		t.Fatal(err)
	}
	if stoppedByUser(row.ID) {
		t.Fatal("held although nobody said no")
	}
}

// A tunnel kept up over a VPN nobody was there to allow waits for it; a
// terminal says why it does not come back.
func TestVPNNotAllowedOnItsOwn(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	ch := make(chan error, 1)
	go func() {
		_, err := a.ensureTunnelCtx(withBackgroundStart(context.Background()), row)
		ch <- fmt.Errorf("target h: dial: %w", err)
	}()
	if err := a.SshRespondAuthPrompt(question(t, a), nil, true); err != nil {
		t.Fatal(err)
	}
	err := soon(t, ch)
	if !tunnelRetryable(err) {
		t.Errorf("the tunnel ends: %v", err)
	}
	if why, down := vpnStaysDown(err); !down || why != `VPN "office" was not connected: you chose Not now` {
		t.Errorf("%v %q", down, why)
	}
	if _, down := vpnStaysDown(fmt.Errorf("direct dial failed: %w", &vpnStartError{err})); down {
		t.Error("the direct way is given up after one try")
	}
	// Behind a jump host that the user's connect was building.
	users := fmt.Errorf("jump gw: %w", &vpnLeftDown{name: "office", why: errVPNDeclined})
	if tunnelRetryable(users) || tunnelRetryable(waitsForVPN(context.Background(), users)) || !tunnelRetryable(waitsForVPN(withBackgroundStart(context.Background()), users)) {
		t.Error("the answer to one connect decides for another")
	}
	if ctx := sameAsker(context.Background(), withAfterDrop(context.Background())); isBackgroundStart(ctx) || !comesBackOnItsOwn(ctx) {
		t.Error("a password server's request lost who asked")
	}
	page := &tunnelhelper.LoginError{Err: errors.New("timed out"), Browser: true}
	if _, down := vpnStaysDown(fmt.Errorf("dial: %w", page)); !down {
		t.Error("a browser sign-in nobody finished opens page after page")
	}
	if _, down := vpnStaysDown(&tunnelhelper.LoginError{Err: errors.New("timed out")}); down {
		t.Error("a login the app fills in itself may work the next time")
	}
	if _, down := vpnStaysDown(errors.New("i/o timeout")); down {
		t.Error("a network error ends the reconnects")
	}
}

// The browser of a VPN that stays down is not opened on pages that cannot load.
func TestBrowserOfAVPNByHand(t *testing.T) {
	a, row := vpnAskApp(t, onDemandManual)
	if _, err := a.NetworkProfileOpenBrowser(row.ID, "http://wiki.example.com"); !errors.Is(err, errVPNByHand) {
		t.Fatal(err)
	}
}

// Cancel on the connect takes away the question its password server caused.
func TestCancelEndsAPasswordServersQuestion(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	connect, cancel := context.WithCancel(sshlayer.AskedNow(context.Background()))
	ch := make(chan error, 1)
	go func() { ch <- a.mayStartVPN(sameAsker(context.Background(), connect), row) }()
	question(t, a)
	cancel()
	if err := soon(t, ch); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Tabs opened one after the other as one action get one answer; what is opened
// besides or after them asks, also when it finds the same jump host being built.
func TestOpenTogetherIsOneAnswer(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	a.OpenTogether("w", []string{"c1", "c2"})
	t.Cleanup(func() { a.OpenTogetherDone("w") })
	ch := make(chan error, 1)
	go func() { ch <- a.mayStartVPN(askedFor(context.Background(), "c1"), row) }()
	if err := a.SshRespondAuthPrompt(question(t, a), nil, true); err != nil {
		t.Fatal(err)
	}
	no := soon(t, ch)
	second := askedFor(context.Background(), "c2")
	if err := a.mayStartVPN(second, row); !errors.Is(err, errVPNDeclined) {
		t.Fatalf("the second tab: %v", err)
	}
	besides := askedFor(context.Background(), "c3")
	if vpnDeclinedFor(besides, row.ID) {
		t.Fatal("a connection opened by itself meanwhile is refused")
	}
	if mayAskItself(second, no) || !mayAskItself(besides, no) || mayAskItself(withBackgroundStart(besides), no) {
		t.Fatal("who may build the jump host again")
	}
	a.OpenTogetherDone("w")
	if vpnDeclinedFor(askedFor(context.Background(), "c2"), row.ID) {
		t.Fatal("a tab opened again afterwards is refused")
	}
}

// A tab's own dial ends its question when the tab has no connect to cancel.
func TestSameAskerKeepsTheDialsCancel(t *testing.T) {
	dial, stop := context.WithCancel(context.Background())
	ctx := sameAsker(dial, sshlayer.AskedNow(context.Background()))
	stop()
	select {
	case <-cancelled(ctx):
	case <-time.After(5 * time.Second):
		t.Fatal("the closed tab's question stays")
	}
}

// "Leave it down" chosen while the question stands is the answer.
func TestLeaveItDownEndsTheQuestion(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	ch := make(chan error, 1)
	go func() { ch <- a.mayStartVPN(askedNow(context.Background()), row) }()
	id := question(t, a)
	if _, err := a.NetworkProfileSetOnDemand(row.ID, onDemandManual); err != nil {
		t.Fatal(err)
	}
	_ = a.SshRespondAuthPrompt(id, []string{"yes"}, false) // a late click, or the question is gone
	if err := soon(t, ch); !errors.Is(err, errVPNByHand) {
		t.Fatal(err)
	}
}

func TestQuitDoesNotWaitForAnAnswer(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	ch := make(chan error, 1)
	go func() { ch <- a.mayStartVPN(askedNow(context.Background()), row) }()
	question(t, a)
	a.appClosing.Store(true)
	if err := soon(t, ch); !errors.Is(err, errVPNNoAnswer) {
		t.Fatal(err)
	}
	if err := a.mayStartVPN(askedNow(context.Background()), row); !errors.Is(err, errVPNNoAnswer) {
		t.Fatalf("asked while quitting: %v", err)
	}
}

// The way to a password server is settled before the request: a refusal and a
// Cancel end it, an answer of the server is the request's to get.
func TestSettleVPN(t *testing.T) {
	a, row := vpnAskApp(t, onDemandAsk)
	if _, err := a.NetworkProfileSetPolicy(row.ID, wg.ModeAuto, false); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	direct := "http://" + ln.Addr().String()
	if err := a.settleVPN(askedNow(context.Background()), row.ID, direct, false); err != nil {
		t.Fatalf("reached directly: %v", err)
	}
	_ = ln.Close() // now only the VPN is left
	settle := func(ctx context.Context) <-chan error {
		ch := make(chan error, 1)
		go func() { ch <- a.settleVPN(ctx, row.ID, direct, false) }()
		return ch
	}
	no := settle(askedNow(context.Background()))
	if err := a.SshRespondAuthPrompt(question(t, a), nil, true); err != nil {
		t.Fatal(err)
	}
	if err := soon(t, no); !errors.Is(err, errVPNDeclined) {
		t.Fatalf("Not now: %v", err)
	}
	connect, cancel := context.WithCancel(askedNow(context.Background()))
	gone := settle(connect)
	question(t, a)
	cancel()
	if err := soon(t, gone); !errors.Is(err, context.Canceled) {
		t.Fatalf("Cancel: %v", err)
	}
}

// A host of a run that began before a Disconnect does not bring the VPN back;
// a yes to the question about it does.
func TestAskedForVPN(t *testing.T) {
	began := time.Now().Add(-time.Minute)
	ctx := sshlayer.AskedSince(context.Background(), began)
	if got := askedForVPN(ctx, "asked-vpn"); !got.Equal(began) {
		t.Fatalf("asked at %v, want the start of the run", got)
	}
	yes := began.Add(30 * time.Second)
	vpnAsks.Lock()
	vpnAsks.yes["asked-vpn"] = yes
	vpnAsks.Unlock()
	defer func() { vpnAsks.Lock(); delete(vpnAsks.yes, "asked-vpn"); vpnAsks.Unlock() }()
	if got := askedForVPN(ctx, "asked-vpn"); !got.Equal(yes) {
		t.Fatalf("asked at %v, want the answer", got)
	}
	if got := askedForVPN(context.Background(), "asked-vpn"); time.Since(got) > time.Second {
		t.Fatalf("an unmarked dial asked at %v", got)
	}
}
