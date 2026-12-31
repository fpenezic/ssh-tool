package main

// Shared bastion (jump) connection multiplexing.
//
// A bulk Connect-all onto N connections behind the SAME jump host used to
// open N separate SSH connections to that bastion - N simultaneous
// handshakes that trip the bastion's MaxStartups (handshakes fail with
// EOF) and stall the batch. This pool dials a shared jump prefix ONCE and
// hands the same *ssh.Client to every target behind it, so the bastion
// sees one connection and each target rides a direct-tcpip channel
// through it (the ControlMaster model).
//
// Wiring: ssh.JumpPrefixHook (set in initialise) calls acquire; Connect
// then dials the target through the returned client and skips building
// the prefix itself. The session calls the returned release on teardown.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"

	"golang.org/x/crypto/ssh"
)

// bastionLingerDefault is how long a shared prefix stays up after its last
// target session closes. Short by default: just enough to cover a quick
// disconnect/reconnect without holding the bastion open - a fresh connect
// + jump comes up fast anyway. Settings -> Connection overrides it.
const bastionLingerDefault = 10 * time.Second

// quietPoolWait bounds how long a caller with nobody to ask waits for a
// bastion a connect is signing in to (as long as its own login may take).
var quietPoolWait = 90 * time.Second

// jumpEntry is one shared jump-prefix connection.
type jumpEntry struct {
	// ready is closed once the build is done: client set, or err (or
	// neither: the chain needs no jump after all).
	ready chan struct{}
	err   error
	// cancelled: the build ended only because its caller cancelled; the
	// waiters, whose contexts are live, build anew instead of failing.
	cancelled bool
	// quiet: built with nobody to ask (a batch run). A waiter that can be
	// asked builds anew instead of failing on a missing login.
	quiet      bool
	onItsOwn   bool        // built for a session that came back on its own
	client     *ssh.Client // the bastion the target dials through
	cleanup    func()      // closes the whole prefix chain
	networkVia string      // first hop transport, propagated to riders
	refs       int         // live target sessions using this prefix
	stopTimer  *time.Timer // idle linger, armed when refs hits 0
	// replaced are credentials whose secret changed while it was being built:
	// it may have signed in with the one before.
	replaced []string
	// keyGone: the accepted key of one of its hosts was forgotten meanwhile.
	keyGone   bool
	closeOnce sync.Once
}

// close runs cleanup once, whoever gets there first (linger, the bastion
// dying, stopAll).
func (e *jumpEntry) close() {
	e.closeOnce.Do(func() {
		if e.cleanup != nil {
			e.cleanup()
		}
	})
}

// jumpPool owns the shared prefixes, keyed by ssh.JumpPrefixKey.
type jumpPool struct {
	mu      sync.Mutex
	entries map[string]*jumpEntry
	// left are the ones out of the pool that something still goes through,
	// with their key.
	left map[*jumpEntry]string
	// build dials a jump prefix. A field so tests can inject a fake
	// without a real bastion; production wires BuildJumpChainVia.
	build func(ctx context.Context, settings *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error)
	// linger returns the current idle linger; nil means the default.
	linger func() time.Duration
	// wait blocks until a bastion connection ends; nil means
	// client.Wait. A field so tests can run with fake clients.
	wait func(*ssh.Client) error
	// credentials says what let a bastion's hops in; nil means
	// ssh.ChainCredentials. A field for the fake clients of tests.
	credentials func(*ssh.Client) sshlayer.Logins
	// onChange, when set, hears that a bastion opened, closed, or went
	// between idle and in use (the status bar). Called without p.mu.
	onChange func()
}

func (p *jumpPool) changed() {
	if p.onChange != nil {
		go p.onChange()
	}
}

// sessions lists the open shared bastions.
func (p *jumpPool) sessions() []BastionSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]BastionSession, 0, len(p.entries))
	for key, e := range p.entries {
		if e.client == nil {
			continue // still being built
		}
		out = append(out, BastionSession{Label: jumpKeyLabel(key), Refs: e.refs, Via: e.networkVia})
	}
	for e, key := range p.left {
		out = append(out, BastionSession{Label: jumpKeyLabel(key), Refs: e.refs, Via: e.networkVia})
	}
	return out
}

// signedInWith lists the shared bastions in use that a credential let in with a
// secret read before then: the way, too, of what has no session of its own, as
// a database tab that is reached from the bastion.
func (p *jumpPool) signedInWith(credentialID string, before time.Time) []CredentialSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []CredentialSession
	add := func(key string, e *jumpEntry) {
		if e.client == nil || e.refs == 0 {
			return
		}
		if read, ok := p.letIn(e.client)[credentialID]; ok && read.Before(before) {
			out = append(out, CredentialSession{ID: jumpKeyLabel(key), Kind: "bastion"})
		}
	}
	for key, e := range p.entries {
		add(key, e)
	}
	for e, key := range p.left {
		add(key, e)
	}
	return out
}

func (p *jumpPool) letIn(c *ssh.Client) sshlayer.Logins {
	if p.credentials != nil {
		return p.credentials(c)
	}
	return sshlayer.ChainCredentials(c)
}

// retire takes the bastions a credential let in out of the pool: its secret is
// another one now, and the next connect has to sign in with that. Riders keep
// theirs until they end.
func (p *jumpPool) retire(credentialID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, e := range p.entries {
		if e.client == nil {
			e.replaced = append(e.replaced, credentialID)
			continue
		}
		if _, ok := p.letIn(e.client)[credentialID]; ok {
			p.takeOut(key, e)
			log.Printf("jump pool: shared bastion for key %q signed in with a secret that was replaced", key)
		}
	}
	p.changed()
}

// retireHost takes the bastions that go through a host out of the pool: its
// accepted key was forgotten, and the next connect has to ask about it.
// Riders keep theirs until they end.
func (p *jumpPool) retireHost(host string, port int) {
	// As in ssh.JumpPrefixKey, where an IPv6 address may have its brackets.
	hop, typed := fmt.Sprintf("\x1f%s:%d|", host, port), fmt.Sprintf("\x1f[%s]:%d|", host, port)
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, e := range p.entries {
		if !strings.Contains(key, hop) && !strings.Contains(key, typed) {
			continue
		}
		if e.client == nil {
			e.keyGone = true
			continue
		}
		p.takeOut(key, e)
	}
	p.changed()
}

// takeOut removes an entry; one that nobody uses is closed. Caller holds p.mu.
func (p *jumpPool) takeOut(key string, e *jumpEntry) {
	delete(p.entries, key)
	if e.stopTimer != nil {
		e.stopTimer.Stop()
		e.stopTimer = nil
	}
	if e.refs == 0 {
		go e.close()
		return
	}
	if p.left == nil {
		p.left = map[*jumpEntry]string{}
	}
	p.left[e] = key
}

func (p *jumpPool) lingerFor() time.Duration {
	if p.linger == nil {
		return bastionLingerDefault
	}
	return p.linger()
}

func newJumpPool() *jumpPool {
	return &jumpPool{
		entries: map[string]*jumpEntry{},
		build: func(ctx context.Context, settings *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
			return sshlayer.BuildJumpChainVia(
				ctx, deps.DB, deps.Vault, settings, deps.HostKeyCB, deps.AlgoLookup, deps.ConnectTimeout)
		},
	}
}

// acquire returns a shared bastion client for the connection's jump
// prefix, building it once and reusing it for later callers (whatever login
// opened it, one typed at its prompt too: it is one user's own way in, and
// each target still signs in for itself). release must
// be called exactly once when the caller's session tears down. Returns
// (nil, nil, "", nil) when the connection has no jump prefix (nothing to
// share) so Connect falls back to building its own chain.
//
// The first acquirer of a key builds it without holding the pool lock;
// later acquirers of that key wait for that build (no thundering herd on
// the bastion), while other keys, releases and peeks go on. A failed build
// fails its waiters with the same error rather than each retrying.
func (p *jumpPool) acquire(
	ctx context.Context,
	settings *store.ResolvedSettings,
	deps sshlayer.JumpPrefixDeps,
) (*ssh.Client, func(), string, error) {
	key := sshlayer.JumpPrefixKey(settings)
	if key == "" {
		return nil, nil, "", nil // no jump prefix; not pooled
	}

	var e *jumpEntry
	var deadline *time.Timer
	for {
		p.mu.Lock()
		e = p.entries[key]
		if e == nil {
			e = &jumpEntry{ready: make(chan struct{}), quiet: !sshlayer.PromptsAllowed(ctx), onItsOwn: comesBackOnItsOwn(ctx)}
			p.entries[key] = e
			p.mu.Unlock()
			client, cleanup, via, err := p.build(ctx, settings, deps)
			p.mu.Lock()
			if err != nil || client == nil {
				// client == nil: the chain resolved to no jump after
				// all; let Connect handle it.
				e.err = err
				e.cancelled = err != nil && ctx.Err() != nil
				delete(p.entries, key)
				close(e.ready)
				p.mu.Unlock()
				return nil, nil, "", err
			}
			if p.entries[key] != e {
				// stopAll ran during the build (shutdown).
				e.err = errors.New("jump pool: shutting down")
				close(e.ready)
				p.mu.Unlock()
				cleanup()
				return nil, nil, "", waitsForVPN(ctx, e.err)
			}
			e.client, e.cleanup, e.networkVia = client, cleanup, via
			close(e.ready)
			go p.watch(key, e)
			log.Printf("jump pool: opened shared bastion for key %q", key)
			p.changed()
			break
		}
		p.mu.Unlock()
		// A connect's build may wait on its user, or on a server that went
		// silent (it has no login deadline); a batch run has one.
		var expire <-chan time.Time
		if !e.quiet && !sshlayer.PromptsAllowed(ctx) {
			if deadline == nil { // one for all rounds of this loop
				deadline = time.NewTimer(quietPoolWait)
				defer deadline.Stop()
			}
			expire = deadline.C
		}
		select {
		case <-e.ready:
		case <-ctx.Done():
			return nil, nil, "", ctx.Err()
		case <-expire:
			return nil, nil, "", fmt.Errorf("another connect has been signing in to this jump host for %s", quietPoolWait)
		}
		p.mu.Lock()
		if e.client == nil {
			p.mu.Unlock()
			if e.cancelled || (e.quiet && sshlayer.PromptsAllowed(ctx)) || (e.onItsOwn && !comesBackOnItsOwn(ctx) && errors.Is(e.err, errStoppedByUser)) || mayAskItself(ctx, e.err) {
				// The builder gave up, could not ask, or had no say over a VPN
				// that was disconnected, or was told Not now before this one
				// began: build again.
				continue
			}
			return nil, nil, "", waitsForVPN(ctx, e.err)
		}
		if p.entries[key] != e {
			// It ended between the build and now: build anew.
			p.mu.Unlock()
			continue
		}
		if e.stopTimer != nil {
			e.stopTimer.Stop()
			e.stopTimer = nil
		}
		break
	}
	e.refs++
	first := e.refs == 1
	if len(e.replaced) > 0 || e.keyGone { // this one rides it, those waiting build anew
		in := p.letIn(e.client)
		if e.keyGone || slices.ContainsFunc(e.replaced, func(id string) bool { _, ok := in[id]; return ok }) {
			p.takeOut(key, e)
		}
		e.replaced, e.keyGone = nil, false
	}
	p.mu.Unlock()
	if first {
		p.changed()
	}

	var released bool
	release := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if released {
			return // defensive; release is called once
		}
		released = true
		e.refs--
		if e.refs > 0 {
			return // riders left
		}
		if p.entries[key] != e {
			delete(p.left, e)
			p.changed()
			go e.close() // it ended, or was dropped with riders still on it
			return
		}
		defer p.changed()
		// Last rider gone: arm the idle linger. If nobody re-acquires the
		// key within the linger, close the prefix and drop the entry.
		if e.stopTimer != nil {
			e.stopTimer.Stop()
		}
		linger := p.lingerFor()
		e.stopTimer = time.AfterFunc(linger, func() {
			p.mu.Lock()
			// Re-check under the lock: a reacquire may have bumped refs.
			if e.refs > 0 || p.entries[key] != e {
				p.mu.Unlock()
				return
			}
			delete(p.entries, key)
			p.mu.Unlock()
			log.Printf("jump pool: shared bastion for key %q idle %s, closing", key, linger)
			e.close()
			p.changed()
		})
	}
	return e.client, release, e.networkVia, nil
}

// watch drops a shared bastion whose connection ended (restart, network
// loss), so the next acquire builds a new one instead of being handed the
// dead client for as long as reconnects keep re-arming the linger.
func (p *jumpPool) watch(key string, e *jumpEntry) {
	wait := p.wait
	if wait == nil {
		wait = (*ssh.Client).Wait
	}
	_ = wait(e.client)
	p.mu.Lock()
	if p.entries[key] == e {
		delete(p.entries, key)
		if e.stopTimer != nil {
			e.stopTimer.Stop()
			e.stopTimer = nil
		}
		log.Printf("jump pool: shared bastion for key %q ended", key)
	}
	delete(p.left, e)
	p.mu.Unlock()
	e.close()
	p.changed()
}

// drop takes a shared bastion that does not answer out of the pool. Its riders
// keep it until they end: their own keepalive decides, the link may come back.
func (p *jumpPool) drop(key string, client *ssh.Client) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.entries[key]
	if e == nil || e.client != client {
		return // somebody else was first
	}
	p.takeOut(key, e)
	log.Printf("jump pool: shared bastion for key %q does not answer, dropped", key)
	p.changed()
}

// peek returns the shared bastion client for a key IF one is already live,
// WITHOUT bumping refs or touching the idle-linger timer. It is for passive
// callers (the liveness probe) that want to ride an existing bastion but must
// never keep it alive or build a new one. Returns nil when no prefix is up.
func (p *jumpPool) peek(key string) *ssh.Client {
	if key == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.entries[key]; e != nil {
		return e.client // nil while the first build runs
	}
	return nil
}

// stopAll closes every shared prefix. Called on app shutdown AFTER
// sessions are torn down (a prefix may itself ride a WG tunnel).
func (p *jumpPool) stopAll() {
	p.mu.Lock()
	entries := slices.Concat(slices.Collect(maps.Values(p.entries)), slices.Collect(maps.Keys(p.left)))
	p.entries, p.left = map[string]*jumpEntry{}, nil
	p.mu.Unlock()
	var closing sync.WaitGroup
	for _, e := range entries {
		if e.stopTimer != nil {
			e.stopTimer.Stop()
		}
		closing.Go(e.close)
	}
	done := make(chan struct{})
	go func() { closing.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(stopAllWait): // one that went silent must not hold up the quit
	}
}

// stopAllWait bounds how long a quit waits for the bastions to close.
var stopAllWait = 2 * time.Second
