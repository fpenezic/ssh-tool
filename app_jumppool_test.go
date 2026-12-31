package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"

	"golang.org/x/crypto/ssh"
)

// jumpSettings builds resolved settings with a single jump host, so
// JumpPrefixKey returns a non-empty key. target varies the final hop
// (which must NOT affect the key).
func jumpSettings(jumpHost, target string) *store.ResolvedSettings {
	return &store.ResolvedSettings{
		Hostname: target,
		Port:     22,
		JumpHost: &store.JumpHostSpec{Hostname: jumpHost, Port: ptrU16(22)},
	}
}

func ptrU16(v uint16) *uint16 { return &v }

// newTestPool returns a pool whose build returns a distinct sentinel
// client per call and counts how many times each prefix was actually
// built and cleaned up.
func newTestPool() (*jumpPool, *int32, *int32) {
	var built, cleaned int32
	p := &jumpPool{
		entries: map[string]*jumpEntry{},
		build: func(ctx context.Context, s *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
			atomic.AddInt32(&built, 1)
			return &ssh.Client{}, func() { atomic.AddInt32(&cleaned, 1) }, "tunnel", nil
		},
		wait: func(*ssh.Client) error { select {} }, // fake clients never end
	}
	return p, &built, &cleaned
}

func TestJumpPoolSharesOnePrefix(t *testing.T) {
	p, built, cleaned := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}

	// Three targets behind the SAME bastion. Same key -> built once.
	c1, r1, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.1"), deps)
	if err != nil {
		t.Fatal(err)
	}
	c2, r2, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.2"), deps)
	if err != nil {
		t.Fatal(err)
	}
	c3, r3, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.3"), deps)
	if err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(built); n != 1 {
		t.Fatalf("built %d times, want 1 (shared bastion)", n)
	}
	if c1 != c2 || c2 != c3 {
		t.Fatal("acquires returned different clients for the same bastion")
	}

	// Releasing the first two must NOT close the shared prefix.
	r1()
	r2()
	if n := atomic.LoadInt32(cleaned); n != 0 {
		t.Fatalf("prefix cleaned up while a rider is live (cleaned=%d)", n)
	}

	// Releasing the last arms the linger; the prefix survives until it fires.
	r3()
	if n := atomic.LoadInt32(cleaned); n != 0 {
		t.Fatalf("prefix cleaned up before linger elapsed (cleaned=%d)", n)
	}
}

func TestJumpPoolReacquireCancelsLinger(t *testing.T) {
	p, built, cleaned := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}
	s := jumpSettings("bastion", "10.0.0.1")

	_, r1, _, _ := p.acquire(context.Background(), s, deps)
	r1() // refs -> 0, linger armed

	// Reacquire before the (10s) linger fires: same entry, no rebuild.
	_, r2, _, _ := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.2"), deps)
	if n := atomic.LoadInt32(built); n != 1 {
		t.Fatalf("rebuilt during linger (built=%d, want 1)", n)
	}
	if n := atomic.LoadInt32(cleaned); n != 0 {
		t.Fatalf("prefix closed despite reacquire (cleaned=%d)", n)
	}
	r2()
}

func TestJumpPoolDifferentBastionsDistinct(t *testing.T) {
	p, built, _ := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}

	_, ra, _, _ := p.acquire(context.Background(), jumpSettings("bastionA", "10.0.0.1"), deps)
	_, rb, _, _ := p.acquire(context.Background(), jumpSettings("bastionB", "10.0.0.2"), deps)
	if n := atomic.LoadInt32(built); n != 2 {
		t.Fatalf("built %d times, want 2 (distinct bastions)", n)
	}
	ra()
	rb()
}

func TestJumpPoolNoJumpNotPooled(t *testing.T) {
	p, built, _ := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}

	// No jump host -> empty key -> acquire declines, nothing built.
	c, rel, _, err := p.acquire(context.Background(),
		&store.ResolvedSettings{Hostname: "10.0.0.1", Port: 22}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if c != nil || rel != nil {
		t.Fatal("direct connection should not be pooled")
	}
	if n := atomic.LoadInt32(built); n != 0 {
		t.Fatalf("built %d times for a no-jump connection, want 0", n)
	}
}

func TestJumpPoolStopAllClosesPrefixes(t *testing.T) {
	p, _, cleaned := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}

	// Two live prefixes.
	p.acquire(context.Background(), jumpSettings("bastionA", "10.0.0.1"), deps)
	p.acquire(context.Background(), jumpSettings("bastionB", "10.0.0.2"), deps)
	p.stopAll()
	if n := atomic.LoadInt32(cleaned); n != 2 {
		t.Fatalf("stopAll cleaned %d prefixes, want 2", n)
	}
}

// Concurrent acquires of the same key must still build exactly once
// (the pool lock serialises the build).
func TestJumpPoolConcurrentAcquireBuildsOnce(t *testing.T) {
	p, built, _ := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}
	var wg sync.WaitGroup
	releases := make([]func(), 20)
	var mu sync.Mutex
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, rel, _, err := p.acquire(context.Background(), jumpSettings("bastion", "t"), deps)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			releases[i] = rel
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if n := atomic.LoadInt32(built); n != 1 {
		t.Fatalf("concurrent acquire built %d times, want 1", n)
	}
	for _, r := range releases {
		if r != nil {
			r()
		}
	}
	_ = time.Now
}

func TestJumpPoolPeek(t *testing.T) {
	p, built, _ := newTestPool()
	deps := sshlayer.JumpPrefixDeps{}
	s := jumpSettings("bastion", "10.0.0.1")
	key := sshlayer.JumpPrefixKey(s)

	// No prefix up yet -> peek returns nil and builds nothing.
	if c := p.peek(key); c != nil {
		t.Fatalf("peek returned a client with no live prefix")
	}
	if n := atomic.LoadInt32(built); n != 0 {
		t.Fatalf("peek built a prefix (built=%d), it must never build", n)
	}
	// Empty key -> nil.
	if c := p.peek(""); c != nil {
		t.Fatalf("peek(\"\") should be nil")
	}

	// Bring a prefix up via acquire; peek now returns the same client without
	// bumping refs (a later single release still tears it down on linger).
	client, release, _, err := p.acquire(context.Background(), s, deps)
	if err != nil {
		t.Fatal(err)
	}
	if pc := p.peek(key); pc != client {
		t.Fatalf("peek returned a different client than the live prefix")
	}
	// peek must not have bumped refs: the one release drops to zero and arms
	// the linger (no panic, entry still present until the timer fires).
	release()
	if p.entries[key] == nil {
		t.Fatalf("prefix removed immediately after single release; peek likely bumped refs")
	}
}

// A bastion whose connection ends is dropped, and the next acquire builds
// a new one instead of getting the dead client back.
func TestJumpPoolDeadBastionRebuilt(t *testing.T) {
	var built, cleaned int32
	var ends sync.Map // *ssh.Client -> chan struct{}
	p := &jumpPool{
		entries: map[string]*jumpEntry{},
		build: func(ctx context.Context, s *store.ResolvedSettings, d sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
			atomic.AddInt32(&built, 1)
			c := &ssh.Client{}
			ends.Store(c, make(chan struct{}))
			return c, func() { atomic.AddInt32(&cleaned, 1) }, "", nil
		},
		wait: func(c *ssh.Client) error {
			ch, _ := ends.Load(c)
			<-ch.(chan struct{})
			return nil
		},
	}
	deps := sshlayer.JumpPrefixDeps{}
	c1, r1, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.1"), deps)
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := ends.Load(c1)
	close(ch.(chan struct{})) // the bastion drops
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&cleaned) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&cleaned) != 1 {
		t.Fatal("dead bastion not cleaned up")
	}
	r1()
	c2, r2, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.2"), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer r2()
	if c2 == c1 || atomic.LoadInt32(&built) != 2 {
		t.Fatalf("dead bastion handed out again (built %d)", atomic.LoadInt32(&built))
	}
	if atomic.LoadInt32(&cleaned) != 1 {
		t.Fatal("the dead bastion was cleaned up twice")
	}
}

// A slow build of one bastion does not hold up another bastion, and
// waiters for the slow one get its client.
func TestJumpPoolSlowBuildDoesNotBlockOthers(t *testing.T) {
	p, _, _ := newTestPool()
	gate := make(chan struct{})
	inner := p.build
	p.build = func(ctx context.Context, s *store.ResolvedSettings, d sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		if s.JumpHost.Hostname == "slow" {
			<-gate
		}
		return inner(ctx, s, d)
	}
	deps := sshlayer.JumpPrefixDeps{}
	var wg sync.WaitGroup
	got := make([]*ssh.Client, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, r, _, err := p.acquire(context.Background(), jumpSettings("slow", "t"), deps)
			if err != nil {
				t.Error(err)
				return
			}
			defer r()
			got[i] = c
		}(i)
	}
	done := make(chan error, 1)
	go func() {
		_, r, _, err := p.acquire(context.Background(), jumpSettings("fast", "t"), deps)
		if err == nil {
			r()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a slow bastion build blocked another bastion")
	}
	close(gate)
	wg.Wait()
	if got[0] == nil || got[0] != got[1] {
		t.Fatal("waiters for one bastion got different clients")
	}
}

// Cancelling the connect that builds a bastion does not fail the others
// waiting for it: one of them builds it again.
func TestJumpPoolBuilderCancelRetries(t *testing.T) {
	p, built, _ := newTestPool()
	inner := p.build
	gate := make(chan struct{})
	var first int32
	p.build = func(ctx context.Context, s *store.ResolvedSettings, d sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		if atomic.CompareAndSwapInt32(&first, 0, 1) {
			<-gate
			return nil, nil, "", ctx.Err()
		}
		return inner(ctx, s, d)
	}
	deps := sshlayer.JumpPrefixDeps{}
	ctx, cancel := context.WithCancel(context.Background())
	builderErr := make(chan error, 1)
	go func() {
		_, _, _, err := p.acquire(ctx, jumpSettings("bastion", "a"), deps)
		builderErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	waiter := make(chan error, 1)
	go func() {
		c, r, _, err := p.acquire(context.Background(), jumpSettings("bastion", "b"), deps)
		if err == nil {
			if c == nil {
				err = errors.New("no client")
			}
			r()
		}
		waiter <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	close(gate)
	if err := <-builderErr; err == nil {
		t.Fatal("the cancelled builder succeeded")
	}
	select {
	case err := <-waiter:
		if err != nil {
			t.Fatalf("waiter failed with the builder's cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter stuck")
	}
	_ = built
}

// A bastion a batch run is dialling fails without a login; a connect that
// was waiting for it can ask, so it dials again instead of failing too.
// Another batch run waiting for it cannot, and fails with it.
func TestJumpPoolAskingWaiterRebuildsQuietFailure(t *testing.T) {
	for _, asking := range []bool{true, false} {
		p, _, _ := newTestPool()
		inner := p.build
		gate, building := make(chan struct{}), make(chan struct{}, 2)
		p.build = func(ctx context.Context, s *store.ResolvedSettings, d sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
			if !sshlayer.PromptsAllowed(ctx) {
				building <- struct{}{}
				<-gate
				return nil, nil, "", errors.New("jump b1: no username")
			}
			return inner(ctx, s, d)
		}
		acquire := func(ctx context.Context) chan error {
			done := make(chan error, 1)
			go func() {
				_, r, _, err := p.acquire(ctx, jumpSettings("bastion", "a"), sshlayer.JumpPrefixDeps{})
				if err == nil {
					r()
				}
				done <- err
			}()
			return done
		}
		builder := acquire(context.Background())
		<-building
		ctx := context.Background()
		if asking {
			ctx = sshlayer.WithPrompts(ctx)
		}
		waiter := acquire(ctx)
		// Let it join the wait; one that comes late ends the same way.
		time.Sleep(50 * time.Millisecond)
		close(gate)
		if err := <-builder; err == nil {
			t.Error("the batch build succeeded without a login")
		}
		if err := <-waiter; (err == nil) != asking {
			t.Errorf("waiter that can ask=%v got %v", asking, err)
		}
	}
}

// A batch run does not wait forever for a connect that is still signing in.
func TestJumpPoolQuietWaitIsBounded(t *testing.T) {
	old := quietPoolWait
	quietPoolWait = 50 * time.Millisecond
	defer func() { quietPoolWait = old }()
	p, _, _ := newTestPool()
	inner := p.build
	gate, building := make(chan struct{}), make(chan struct{})
	p.build = func(ctx context.Context, s *store.ResolvedSettings, d sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		close(building)
		<-gate
		return inner(ctx, s, d)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, r, _, err := p.acquire(sshlayer.WithPrompts(context.Background()), jumpSettings("bastion", "a"), sshlayer.JumpPrefixDeps{}); err == nil {
			r()
		}
	}()
	<-building
	if _, _, _, err := p.acquire(context.Background(), jumpSettings("bastion", "b"), sshlayer.JumpPrefixDeps{}); err == nil {
		t.Error("a batch run got a bastion that was never signed in to")
	}
	close(gate)
	<-done
}

// A bastion that does not answer leaves the pool at once; its riders keep it,
// and it closes with the last of them.
func TestJumpPoolDrop(t *testing.T) {
	p, built, cleaned := newTestPool()
	s := jumpSettings("bastion", "10.0.0.1")
	key := sshlayer.JumpPrefixKey(s)
	get := func() (*ssh.Client, func()) {
		c, release, _, err := p.acquire(context.Background(), s, sshlayer.JumpPrefixDeps{})
		if err != nil {
			t.Fatal(err)
		}
		return c, release
	}
	old, r1 := get()
	_, r2 := get()
	p.drop(key, old)
	p.drop(key, old) // the second one to notice
	fresh, r3 := get()
	if fresh == old || atomic.LoadInt32(built) != 2 {
		t.Fatalf("the dropped bastion was handed out again (built %d)", atomic.LoadInt32(built))
	}
	p.drop(key, old) // late: must not touch the new one
	if p.peek(key) != fresh {
		t.Fatal("a late drop took the new bastion")
	}
	r1()
	time.Sleep(20 * time.Millisecond)
	if n := atomic.LoadInt32(cleaned); n != 0 {
		t.Fatalf("closed under a rider (%d)", n)
	}
	r2()
	for i := 0; i < 100 && atomic.LoadInt32(cleaned) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if n := atomic.LoadInt32(cleaned); n != 1 {
		t.Fatalf("cleaned %d after its last rider, want 1", n)
	}
	r3()
}

// A bastion whose secret was replaced takes no new riders; the ones it has
// keep it and it is named until the last of them ends.
func TestJumpPoolRetiresABastionOnAnOldSecret(t *testing.T) {
	p, built, cleaned := newTestPool()
	p.credentials = func(*ssh.Client) sshlayer.Logins { return sshlayer.Logins{"k": time.UnixMilli(1)} }
	get := func(target string) func() {
		t.Helper()
		_, release, _, err := p.acquire(context.Background(), jumpSettings("bastion", target), sshlayer.JumpPrefixDeps{})
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	closed := func(want int32) {
		t.Helper()
		for i := 0; i < 200 && atomic.LoadInt32(cleaned) != want; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		if n := atomic.LoadInt32(cleaned); n != want {
			t.Fatalf("closed %d, want %d", n, want)
		}
	}
	first := get("10.0.0.1")
	p.retire("other")
	get("10.0.0.2")()
	if n := atomic.LoadInt32(built); n != 1 {
		t.Fatalf("built %d for another credential", n)
	}
	p.retire("k")
	second := get("10.0.0.2")
	if n := atomic.LoadInt32(built); n != 2 {
		t.Fatalf("built %d, the new session rides the old bastion", n)
	}
	if got := p.signedInWith("k", time.Now()); len(got) != 2 {
		t.Errorf("in use: %+v", got)
	}
	first()
	closed(1)
	if got := p.signedInWith("k", time.Now()); len(got) != 1 || len(p.left) != 0 {
		t.Errorf("after the last rider: %+v, left %d", got, len(p.left))
	}
	second() // idle: closed at once
	p.retire("k")
	closed(2)
}

// The secret is replaced while a bastion signs in: the connect that built it
// keeps it, the next one signs in anew.
func TestJumpPoolSecretReplacedDuringTheBuild(t *testing.T) {
	p, built, _ := newTestPool()
	p.credentials = func(*ssh.Client) sshlayer.Logins { return sshlayer.Logins{"k": time.UnixMilli(1)} }
	build := p.build
	p.build = func(ctx context.Context, s *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		if atomic.LoadInt32(built) == 0 {
			p.retire("k")
		}
		return build(ctx, s, deps)
	}
	for i := 1; i <= 3; i++ {
		if _, _, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.1"), sshlayer.JumpPrefixDeps{}); err != nil {
			t.Fatal(err)
		}
		if want := int32(min(i, 2)); atomic.LoadInt32(built) != want {
			t.Fatalf("connect %d: built %d, want %d", i, atomic.LoadInt32(built), want)
		}
	}
	if got := p.sessions(); len(got) != 2 {
		t.Errorf("open bastions: %+v", got)
	}
}

// A bastion that does not answer does not keep the app from quitting, and one
// out of the pool is closed as well.
func TestJumpPoolStopAllDoesNotHang(t *testing.T) {
	old := stopAllWait
	stopAllWait = 50 * time.Millisecond
	defer func() { stopAllWait = old }()
	p, _, cleaned := newTestPool()
	p.credentials = func(*ssh.Client) sshlayer.Logins { return sshlayer.Logins{"k": time.UnixMilli(1)} }
	if _, _, _, err := p.acquire(context.Background(), jumpSettings("a", "10.0.0.1"), sshlayer.JumpPrefixDeps{}); err != nil {
		t.Fatal(err)
	}
	p.retire("k")
	silent := make(chan struct{})
	defer close(silent)
	p.entries["silent"] = &jumpEntry{client: &ssh.Client{}, cleanup: func() { <-silent }}
	start := time.Now()
	p.stopAll()
	if d := time.Since(start); d > 5*time.Second || atomic.LoadInt32(cleaned) != 1 {
		t.Errorf("took %v, closed %d", d, atomic.LoadInt32(cleaned))
	}
}

// The accepted key of a bastion is forgotten: the next connect goes through a
// new one, which asks. Other hosts and ports keep theirs.
func TestJumpPoolRetiresAHostWhoseKeyIsForgotten(t *testing.T) {
	p, built, _ := newTestPool()
	get := func(want int32) {
		t.Helper()
		if _, _, _, err := p.acquire(context.Background(), jumpSettings("bastion", "10.0.0.1"), sshlayer.JumpPrefixDeps{}); err != nil {
			t.Fatal(err)
		}
		if n := atomic.LoadInt32(built); n != want {
			t.Fatalf("built %d, want %d", n, want)
		}
	}
	port := 0
	for _, prt := range []int{22, 0} {
		if strings.Contains(sshlayer.JumpPrefixKey(jumpSettings("bastion", "10.0.0.1")), fmt.Sprintf("bastion:%d|", prt)) {
			port = prt
		}
	}
	get(1)
	p.retireHost("astion", port)
	p.retireHost("bastion", port+1)
	get(1)
	p.retireHost("bastion", port)
	get(2)

	// While it signs in: the connect that built it keeps it.
	p.retireHost("bastion", port)
	build := p.build
	p.build = func(ctx context.Context, s *store.ResolvedSettings, deps sshlayer.JumpPrefixDeps) (*ssh.Client, func(), string, error) {
		if atomic.LoadInt32(built) == 2 {
			p.retireHost("bastion", port)
		}
		return build(ctx, s, deps)
	}
	get(3)
	get(4)
	get(4)

	six := func() {
		if _, _, _, err := p.acquire(context.Background(), jumpSettings("[2001:db8::1]", "10.0.0.1"), sshlayer.JumpPrefixDeps{}); err != nil {
			t.Fatal(err)
		}
	}
	six()
	p.retireHost("2001:db8::1", port)
	six()
	if n := atomic.LoadInt32(built); n != 6 {
		t.Fatalf("an address in brackets: built %d, want 6", n)
	}
}
