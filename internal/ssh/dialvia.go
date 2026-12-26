package ssh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// DialVia opens a TCP connection to addr the way a connect to settings
// would reach that host: through its jump chain when it has one (the
// address is dialed FROM the last bastion, as a direct-tcpip channel), else
// from this machine over the connection's network profile, else directly.
// For "talk to a non-SSH port on that host" callers such as the TLS check.
//
// The jump prefix comes from the shared-bastion pool when it is wired, so
// checking many hosts behind one bastion opens one connection to it. The
// returned cleanup closes the connection and releases the bastion; call it
// exactly once.
//
// A *string under DialedViaKey in ctx is set to how the way there starts:
// "tunnel" when it goes over the network profile's VPN.
func DialVia(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	addr string,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	timeout time.Duration,
) (net.Conn, func(), error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if len(buildHopChain(settings)) <= 1 {
		conn, via, err := firstHopDial(ctx, settings, addr, timeout)
		if err != nil {
			return nil, func() {}, err
		}
		dialedVia(ctx, via)
		return conn, func() { _ = conn.Close() }, nil
	}
	c, done, err := dialViaJump(ctx, db, vault, settings, addr, hostKeyCB, algoLookup, timeout)
	if dropSilentPrefix(ctx, settings, err) {
		c, done, err = dialViaJump(ctx, db, vault, settings, addr, hostKeyCB, algoLookup, timeout)
	}
	return c, done, err
}

// DialedViaKey: see DialVia.
type DialedViaKey struct{}

func dialedVia(ctx context.Context, via string) {
	if p, ok := ctx.Value(DialedViaKey{}).(*string); ok && p != nil {
		*p = via
	}
}

func dialViaJump(
	ctx context.Context,
	db *store.DB,
	vault *creds.Vault,
	settings *store.ResolvedSettings,
	addr string,
	hostKeyCB ssh.HostKeyCallback,
	algoLookup HostKeyAlgoLookup,
	timeout time.Duration,
) (net.Conn, func(), error) {
	var (
		client  *ssh.Client
		release func()
		shared  bool
		via     string
	)
	if JumpPrefixHook != nil {
		c, rel, v, err := JumpPrefixHook(ctx, settings, JumpPrefixDeps{
			DB: db, Vault: vault, HostKeyCB: hostKeyCB, AlgoLookup: algoLookup, ConnectTimeout: timeout,
		})
		if err != nil {
			return nil, func() {}, fmt.Errorf("jump host: %w", err)
		}
		client, release, shared, via = c, rel, c != nil, v
	}
	if client == nil {
		c, cleanup, v, err := BuildJumpChainVia(ctx, db, vault, settings, hostKeyCB, algoLookup, timeout)
		if err != nil {
			return nil, func() {}, fmt.Errorf("jump host: %w", err)
		}
		if c == nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("jump host: chain resolved to nothing")
		}
		client, release, via = c, cleanup, v
	}

	c, err := dialThroughCtx(ctx, client, addr, timeout)
	if err != nil {
		release()
		markShared(err, shared)
		if silent := (*JumpSilentError)(nil); errors.As(err, &silent) {
			return nil, func() {}, fmt.Errorf("jump host: %w", err)
		}
		return nil, func() {}, fmt.Errorf("dial %s from the jump host: %w", addr, err)
	}
	dialedVia(ctx, via)
	return c, func() { _ = c.Close(); release() }, nil
}

// dialThrough opens a direct-tcpip channel to addr through client, bounded
// by timeout. ssh.Client.Dial takes no context, and the bastion only gives
// up on an unreachable target after its OWN TCP timeout (about two minutes
// on Linux) - so without this a stopped host behind a bastion sat on
// "connecting" long past the user's connect timeout.
func dialThrough(client *ssh.Client, addr string, timeout time.Duration) (net.Conn, error) {
	return dialThroughCtx(context.Background(), client, addr, timeout)
}

const (
	jumpAskAfter = 3 * time.Second // when a dial through a jump host is slow
	jumpAnswerIn = 8 * time.Second // what a live one gets to answer
)

// JumpSilentError is a dial through a jump host that itself no longer answers,
// because it or the way to it (a VPN) is gone: the server behind it was never
// tried, and is not to blame.
type JumpSilentError struct {
	client *ssh.Client
	after  time.Duration
	shared bool // client came from the shared bastions
}

func (e *JumpSilentError) Error() string {
	return fmt.Sprintf("the open connection to the jump host does not answer (waited %s)", e.after.Round(time.Second))
}

// JumpPrefixDropHook, when set, takes a shared bastion that does not answer out
// of use, so that the next connect signs in anew.
var JumpPrefixDropHook func(settings *store.ResolvedSettings, client *ssh.Client)

// dropSilentPrefix reports whether err is a silent shared bastion, now out of
// use. Trying once more then goes the whole way again: it gets there when the
// way is back, and otherwise fails at the step that is really down.
func dropSilentPrefix(ctx context.Context, settings *store.ResolvedSettings, err error) bool {
	var silent *JumpSilentError
	if !errors.As(err, &silent) || !silent.shared || JumpPrefixDropHook == nil {
		return false
	}
	JumpPrefixDropHook(settings, silent.client)
	return ctx.Err() == nil
}

// askJump asks the far end of client for any answer. The channel closes when
// one came, or the connection ended (what waits on it fails by itself then).
//
// Dials share a question that is still open: requests on one connection wait
// for each other, and one that is never answered holds its goroutine.
func askJump(client *ssh.Client) <-chan struct{} {
	jumpAsks.Lock()
	defer jumpAsks.Unlock()
	if ch := jumpAsks.open[client]; ch != nil {
		return ch
	}
	ch := make(chan struct{})
	jumpAsks.open[client] = ch
	go func() {
		_, _, _ = client.SendRequest("keepalive@ssh-tool", true, nil)
		jumpAsks.Lock()
		delete(jumpAsks.open, client)
		jumpAsks.Unlock()
		close(ch)
	}()
	return ch
}

var jumpAsks = struct {
	sync.Mutex
	open map[*ssh.Client]chan struct{}
}{open: map[*ssh.Client]chan struct{}{}}

// dialThroughCtx is dialThrough that also gives up when ctx is cancelled, and
// with a *JumpSilentError when client itself does not answer.
func dialThroughCtx(ctx context.Context, client *ssh.Client, addr string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 && ctx.Done() == nil {
		return client.Dial("tcp", addr)
	}
	var expire <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expire = t.C
	}
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := client.Dial("tcp", addr)
		ch <- res{c, err}
	}()
	// The late result, if any, is closed when it arrives.
	drop := func() {
		go func() {
			if r := <-ch; r.c != nil {
				_ = r.c.Close()
			}
		}()
	}
	askAfter, answerIn := jumpAskAfter, jumpAnswerIn
	if timeout > 0 { // a short timeout still leaves time for an answer
		askAfter = min(askAfter, timeout/3)
		answerIn = min(answerIn, timeout/2)
	}
	ask := time.NewTimer(askAfter)
	defer ask.Stop()
	var answered <-chan struct{}
	var silent <-chan time.Time
	for {
		select {
		case r := <-ch:
			return r.c, r.err
		case <-ctx.Done():
			drop()
			return nil, ctx.Err()
		case <-expire:
			drop()
			return nil, fmt.Errorf("no answer within %s", timeout)
		case <-ask.C:
			answered = askJump(client)
			t := time.NewTimer(answerIn)
			defer t.Stop()
			silent = t.C
		case <-answered:
			answered, silent = nil, nil
		case <-silent:
			drop()
			return nil, &JumpSilentError{client: client, after: askAfter + answerIn}
		}
	}
}

// jumpDialErr names the hop a dial through hop i-1 failed at: hop i, or the
// jump host itself when that is the one that does not answer.
func jumpDialErr(chain []hop, i int, err error) error {
	var silent *JumpSilentError
	if errors.As(err, &silent) {
		if i == 0 { // over a bastion held outside this chain
			return fmt.Errorf("jump host: %w", err)
		}
		return fmt.Errorf("%s: %w", chain[i-1].Label, err)
	}
	return fmt.Errorf("%s: dial through jump: %w", chain[i].Label, err)
}

func markShared(err error, shared bool) {
	var silent *JumpSilentError
	if errors.As(err, &silent) {
		silent.shared = shared
	}
}
