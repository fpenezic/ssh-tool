package bitwarden

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// fakeSecrets implements SecretReader over a fixed map; unlocked togglable.
type fakeSecrets struct {
	vals     map[string]string
	unlocked bool
}

func (s *fakeSecrets) Get(acct string) (string, bool, error) {
	v, ok := s.vals[acct]
	return v, ok, nil
}
func (s *fakeSecrets) Unlocked() bool { return s.unlocked }

// plainSealer is an identity sealer (the on-disk crypto is exercised elsewhere;
// here we only care about cache round-trip).
type plainSealer struct{}

func (plainSealer) Seal(b []byte) ([]byte, error) { return append([]byte{}, b...), nil }
func (plainSealer) Open(b []byte) ([]byte, error) { return append([]byte{}, b...), nil }

// fakeSyncer returns a fixed payload and counts calls; can be flipped offline.
type fakeSyncer struct {
	payload []byte
	calls   int32
	offline bool
	err     error
}

func (f *fakeSyncer) Sync(_ context.Context, _ store.BitwardenServer, _ Credentials) ([]byte, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.err != nil {
		return nil, f.err
	}
	if f.offline {
		return nil, errors.New("network down")
	}
	return f.payload, nil
}

func newTestManager(t *testing.T, fx fixture, syncer Syncer) (*Manager, *store.DB, store.BitwardenServer) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	srv, err := db.CreateBitwardenServer(store.BitwardenServer{
		Name:      "vw",
		ServerURL: "https://vault.example.com",
		APIKeyRef: "apikey-acct",
		MasterRef: "master-acct",
	})
	if err != nil {
		t.Fatal(err)
	}
	secrets := &fakeSecrets{
		vals:     map[string]string{"master-acct": testMaster},
		unlocked: true,
	}
	lookup := func(ref string) (Credentials, error) {
		return Credentials{ClientID: "id", ClientSecret: "sec"}, nil
	}
	m := newManager(db, secrets, plainSealer{}, lookup, syncer, t.TempDir())
	return m, db, *srv
}

func TestManagerFetchThenCache(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)

	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}

	sec, fresh, err := m.Resolve(ref)
	if err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	if sec != "personal-pass" {
		t.Fatalf("got %q", sec)
	}
	if fresh != FreshFetched {
		t.Fatalf("first resolve freshness: %v", fresh)
	}

	// Second resolve within staleAfter must not re-sync (served from open state).
	_, fresh2, err := m.Resolve(ref)
	if err != nil {
		t.Fatal(err)
	}
	if fresh2 != FreshCached {
		t.Fatalf("second resolve freshness: %v", fresh2)
	}
	if got := atomic.LoadInt32(&syncer.calls); got != 1 {
		t.Fatalf("expected 1 sync call, got %d", got)
	}
}

func TestManagerSyncForcesFetch(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)

	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.orgCID, Field: FieldPassword}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Sync(srv.ID); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got := atomic.LoadInt32(&syncer.calls); got != 2 {
		t.Fatalf("expected 2 sync calls after forced Sync, got %d", got)
	}
}

func TestManagerStaleFallbackOnOffline(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)

	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	// Drop the in-memory open state so the next resolve must re-load, then go
	// offline: the sealed cache must serve the secret marked stale.
	m.Forget()
	syncer.offline = true

	sec, fresh, err := m.Resolve(ref)
	if err != nil {
		t.Fatalf("offline resolve: %v", err)
	}
	if sec != "personal-pass" {
		t.Fatalf("offline got %q", sec)
	}
	if fresh != FreshStale {
		t.Fatalf("offline freshness: %v", fresh)
	}
}

func TestManagerForgetOnLock(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)

	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	m.Forget()
	m.mu.Lock()
	n := len(m.open)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("Forget left %d open states", n)
	}
}

func TestManagerLockedRejects(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)
	m.secrets.(*fakeSecrets).unlocked = false

	_, _, err := m.Resolve(store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword})
	if !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("want ErrVaultLocked, got %v", err)
	}
}

// A server that answers and refuses is not "unreachable": the forced sync says
// so, while connects keep the copy they have.
func TestManagerSyncRefused(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)
	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	syncer.err = &RefusedError{Op: "login", Status: 400, Msg: "no version"}
	refused := func(when string) {
		t.Helper()
		var re *RefusedError
		var kept *KeptCopyError
		if _, err := m.Sync(srv.ID); !errors.As(err, &re) || !errors.As(err, &kept) || !strings.HasPrefix(err.Error(), "Not synced, the copy from the last sync stays in use") {
			t.Fatalf("%s: sync error %v", when, err)
		}
		if sec, _, err := m.Resolve(ref); err != nil || sec != "personal-pass" {
			t.Fatalf("%s: resolve %q, %v", when, sec, err)
		}
	}
	refused("open copy")
	// A connect right after the refused sync does not change its result.
	st, err := m.ensureOpen(context.Background(), srv, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	if st.fresh != FreshStale || st.syncErr == nil {
		t.Fatalf("a connect changed the sync's result: %v, %v", st.fresh, st.syncErr)
	}
	m.Forget() // only the cache on disk is left
	refused("cache on disk")
	// Nothing to go on with is another case, whatever the server's text says.
	m.DeleteCache(srv.ID)
	msg := syncer.err
	syncer.err = &RefusedError{Op: "login", Status: 400, Msg: "Not synced, the copy from the last sync stays in use"}
	var kept *KeptCopyError
	if _, err := m.Sync(srv.ID); err == nil || errors.As(err, &kept) || strings.HasPrefix(err.Error(), "Not synced") {
		t.Fatalf("no copy: %v", err)
	}
	syncer.err = nil
	if _, err := m.Sync(srv.ID); err != nil {
		t.Fatal(err)
	}
	syncer.err = msg
	syncer.err, syncer.offline = nil, true
	if fresh, err := m.Sync(srv.ID); err != nil || fresh != FreshStale {
		t.Fatalf("offline: %v, %v", fresh, err)
	}
	syncer.offline = false
	if fresh, err := m.Sync(srv.ID); err != nil || fresh == FreshStale {
		t.Fatalf("back again: %v, %v", fresh, err)
	}
}

// An answer that cannot be read does not replace the copy that can.
func TestManagerUnreadableAnswerKeepsCache(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, db, srv := newTestManager(t, fx, syncer)
	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	before, err := db.GetBitwardenServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	syncer.payload = []byte(`{"profile":{"key":"9.unknown"}}`)
	if _, err := m.Sync(srv.ID); err == nil {
		t.Fatal("an unreadable answer was taken")
	}
	if after, err := db.GetBitwardenServer(srv.ID); err != nil || after.LastHash != before.LastHash {
		t.Fatalf("it was recorded as the last sync: %v", err)
	}
	m.Forget() // as after a restart
	syncer.offline = true
	if sec, fresh, err := m.Resolve(ref); err != nil || sec != "personal-pass" || fresh != FreshStale {
		t.Fatalf("offline: %q, %v, %v", sec, fresh, err)
	}
}

// hookSyncer runs during while the request is out.
type hookSyncer struct {
	payload []byte
	during  func()
	urls    []string
}

func (h *hookSyncer) Sync(_ context.Context, srv store.BitwardenServer, _ Credentials) ([]byte, error) {
	h.urls = append(h.urls, srv.ServerURL)
	if h.during != nil {
		h.during()
	}
	return h.payload, nil
}

// An answer of the server a registration named before is not kept for the one
// it names now.
func TestManagerLateAnswerAfterChange(t *testing.T) {
	fx := buildFixture(t)
	syncer := &hookSyncer{payload: fx.sync}
	m, db, srv := newTestManager(t, fx, syncer)
	changed := srv
	changed.ServerURL = "https://other.example.com"
	syncer.during = func() {
		if _, err := db.UpdateBitwardenServer(changed); err != nil {
			t.Error(err)
		}
		m.DeleteCache(srv.ID)
	}
	if _, err := m.Sync(srv.ID); err == nil {
		t.Fatal("the late answer was taken")
	}
	if _, err := m.readCache(srv.ID); err == nil {
		t.Fatal("the late answer is on disk")
	}
	// A caller that read the registration before the change asks the new server.
	syncer.during = nil
	if _, err := m.ensureOpen(context.Background(), srv, true); err != nil {
		t.Fatal(err)
	}
	if got := syncer.urls[len(syncer.urls)-1]; got != changed.ServerURL {
		t.Fatalf("asked %s", got)
	}
}

// A copy that cannot be stored does not stop the login it was fetched for.
func TestManagerCacheWriteFails(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, db, srv := newTestManager(t, fx, syncer)
	good := m.cacheDir
	m.cacheDir = filepath.Join(good, "file")
	if err := os.WriteFile(m.cacheDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if sec, fresh, err := m.Resolve(ref); err != nil || sec != "personal-pass" || fresh != FreshFetched {
		t.Fatalf("%q, %v, %v", sec, fresh, err)
	}
	if got, err := db.GetBitwardenServer(srv.ID); err != nil || got.LastHash != "" {
		t.Fatalf("recorded as stored: %v", err)
	}
	if fresh, err := m.Sync(srv.ID); err != nil || fresh != FreshUnsaved {
		t.Fatalf("the one who asked is not told: %v, %v", fresh, err)
	}
	m.cacheDir = good
	if fresh, err := m.Sync(srv.ID); err != nil || fresh != FreshFetched {
		t.Fatalf("%v, %v", fresh, err)
	}
	if _, err := m.readCache(srv.ID); err != nil {
		t.Fatalf("the next sync did not store it: %v", err)
	}
}

// A file on disk that is not the answer its hash names is not taken for it.
func TestManagerCacheAndHashDisagree(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)
	if _, err := m.Sync(srv.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.writeCache(srv.ID, []byte(`{"other":true}`)); err != nil {
		t.Fatal(err)
	}
	if fresh, err := m.Sync(srv.ID); err != nil || fresh != FreshFetched {
		t.Fatalf("%v, %v", fresh, err)
	}
	if got, err := m.readCache(srv.ID); err != nil || string(got) != string(fx.sync) {
		t.Fatalf("the file was not put right: %v", err)
	}
}

// The open vault is kept over an older file when the next sync fails.
func TestManagerUnsavedVaultOutlivesOldFile(t *testing.T) {
	fx := buildFixture(t)
	syncer := &fakeSyncer{payload: fx.sync}
	m, _, srv := newTestManager(t, fx, syncer)
	if _, err := m.Sync(srv.ID); err != nil {
		t.Fatal(err)
	}
	newer := m.open[srv.ID].vault
	syncer.offline = true
	if fresh, err := m.Sync(srv.ID); err != nil || fresh != FreshStale {
		t.Fatalf("%v, %v", fresh, err)
	}
	if m.open[srv.ID].vault != newer {
		t.Fatal("the file on disk replaced the open vault")
	}
	ref := store.BitwardenRef{ServerID: srv.ID, CipherID: fx.personalCID, Field: FieldPassword}
	if sec, _, err := m.Resolve(ref); err != nil || sec != "personal-pass" {
		t.Fatalf("%q, %v", sec, err)
	}
}

type refusedDial struct{}

func (refusedDial) Error() string                     { return "the VPN stays down" }
func (refusedDial) RetryAfter() (time.Duration, bool) { return time.Minute, true }

func TestNotTried(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("sync: %w", refusedDial{}), true},
		{fmt.Errorf("sync: %w", context.Canceled), true},
		{context.DeadlineExceeded, false},
		{errors.New("HTTP 502"), false},
		{nil, false},
	} {
		if _, got := notTried(c.err); got != c.want {
			t.Errorf("%v: %v", c.err, got)
		}
	}
}

func TestLookedAt(t *testing.T) {
	left := func(err error) time.Duration { return staleAfter - time.Since(lookedAt(err)) }
	if d := left(refusedDial{}); d > time.Minute || d < 50*time.Second {
		t.Errorf("not allowed: next look in %v", d)
	}
	if d := left(context.Canceled); d > 0 {
		t.Errorf("cancelled: next look in %v", d)
	}
	if d := left(errors.New("HTTP 502")); d < staleAfter-time.Second {
		t.Errorf("no answer: next look in %v", d)
	}
}
