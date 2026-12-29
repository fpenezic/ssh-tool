package infisical

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ssh-tool/internal/store"
)

// slowLogin is a server whose login answers only when let go; it notes the
// requests it gets.
type slowLogin struct {
	mu      sync.Mutex
	got     []string
	reached chan struct{}
	answer  chan struct{}
	once    sync.Once
}

func (s *slowLogin) release() { s.once.Do(func() { close(s.answer) }) }

func (s *slowLogin) seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.got, ", ")
}

func (s *slowLogin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	login := strings.HasSuffix(r.URL.Path, "/login")
	s.mu.Lock()
	s.got = append(s.got, map[bool]string{true: "login", false: "read"}[login]+r.Header.Get("Authorization"))
	s.mu.Unlock()
	if login {
		s.reached <- struct{}{}
		<-s.answer
		_, _ = w.Write([]byte(`{"accessToken":"tok-A","expiresIn":3600}`))
		return
	}
	_, _ = w.Write([]byte(`{"secret":{"secretKey":"K","secretValue":"from-A"}}`))
}

func startSlowResolve(t *testing.T) (*Manager, store.InfisicalServer, store.InfisicalRef, *slowLogin, chan error) {
	m, srv := newTestManager(t, &fakeInfisical{secretVal: "from-B"})
	slow := &slowLogin{reached: make(chan struct{}, 1), answer: make(chan struct{})}
	ts := httptest.NewServer(slow)
	t.Cleanup(ts.Close)
	a := srv
	a.ServerURL = ts.URL
	if _, err := m.store.UpdateInfisicalServer(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(slow.release) // before ts.Close, which waits for the request
	ref := store.InfisicalRef{ServerID: srv.ID, ProjectID: "p", Environment: "prod", SecretPath: "/", Key: "K"}
	done := make(chan error, 1)
	go func() { _, _, err := m.Resolve(ref); done <- err }()
	<-slow.reached
	return m, srv, ref, slow, done
}

// The vault locks while a login is on its way: its token is not kept, nothing
// is read with it and nothing comes back.
func TestLockDuringLogin(t *testing.T) {
	m, srv, _, slow, done := startSlowResolve(t)
	m.Forget()
	slow.release()
	if err := <-done; !errors.Is(err, ErrVaultLocked) {
		t.Errorf("resolve: %v", err)
	}
	m.mu.Lock()
	_, kept := m.tokens[srv.ID]
	m.mu.Unlock()
	if kept || slow.seen() != "login" {
		t.Errorf("token kept %v, server got: %s", kept, slow.seen())
	}
}

// The registration moves to another server while a login is on its way: the
// new one never sees the old one's token.
func TestServerChangedDuringLogin(t *testing.T) {
	m, srv, ref, slow, done := startSlowResolve(t)
	var mu sync.Mutex
	var auth []string
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/login") {
			_, _ = w.Write([]byte(`{"accessToken":"tok-B","expiresIn":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"secret":{"secretKey":"K","secretValue":"from-B"}}`))
	}))
	defer b.Close()
	srv.ServerURL = b.URL
	if _, err := m.store.UpdateInfisicalServer(srv); err != nil {
		t.Fatal(err)
	}
	m.DeleteCache(srv.ID)
	slow.release()
	if err := <-done; err == nil {
		t.Error("a secret of the old server was returned")
	}
	if _, err := m.readCache(ref); err == nil {
		t.Error("the old server's value was kept for the new one")
	}
	got, _, err := m.Resolve(ref)
	if err != nil || got != "from-B" {
		t.Errorf("after the change: %q, %v", got, err)
	}
	if strings.Join(auth, ",") != ",Bearer tok-B" {
		t.Errorf("the new server got %q", auth)
	}
}

// A server whose key is not stored on this machine is no locked vault: the
// last known value still serves, for a known server and for a search.
func TestMissingKeyStillServesTheCache(t *testing.T) {
	fake := &fakeInfisical{secretVal: "v"}
	m, srv := newTestManager(t, fake)
	m.cacheDir = filepath.Join(t.TempDir(), "[work]") // no pattern
	for _, id := range []string{srv.ID, "of-another-machine"} {
		ref := store.InfisicalRef{ServerID: id, ProjectID: "p", Environment: "prod", SecretPath: "/", Key: "K"}
		lookup := m.lookup
		if v, _, err := m.Resolve(ref); err != nil || v != "v" {
			t.Fatalf("%s: %q, %v", id, v, err)
		}
		m.Forget()
		m.lookup = func(string) (Credentials, error) { return Credentials{}, ErrVaultLocked }
		if v, fresh, err := m.Resolve(ref); err != nil || v != "v" || fresh != FreshStale {
			t.Errorf("%s: %q, %s, %v", id, v, fresh, err)
		}
		m.lookup = lookup
	}
}

// Another network profile is another way there: a login under way does not
// go on by the old one.
func TestNetworkChangedDuringLogin(t *testing.T) {
	m, srv, _, slow, done := startSlowResolve(t)
	now, err := m.store.GetInfisicalServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	now.NetworkProfileID = "vpn"
	if _, err := m.store.UpdateInfisicalServer(*now); err != nil {
		t.Fatal(err)
	}
	slow.release()
	if err := <-done; err == nil || slow.seen() != "login" {
		t.Errorf("%v, server got: %s", err, slow.seen())
	}
}

// The same for a credential of another machine, whose value is cached under
// that machine's server id: the old server's value does not come back.
func TestServerChangedForAnotherMachinesCredential(t *testing.T) {
	m, srv := newTestManager(t, &fakeInfisical{secretVal: "from-A"})
	ref := store.InfisicalRef{ServerID: "of-another-machine", ProjectID: "p", Environment: "prod", SecretPath: "/", Key: "K"}
	if _, _, err := m.Resolve(ref); err != nil {
		t.Fatal(err)
	}
	srv.ServerURL = "http://127.0.0.1:1" // answers nothing
	if _, err := m.store.UpdateInfisicalServer(srv); err != nil {
		t.Fatal(err)
	}
	m.DeleteCache(srv.ID)
	if v, _, err := m.Resolve(ref); err == nil {
		t.Errorf("got %q of the server before the edit", v)
	}
}

// The last value outlives a refresh that cannot be written, and a refresh by
// another server leaves one file.
func TestCacheReplacedOnlyByANewValue(t *testing.T) {
	m, _ := newTestManager(t, &fakeInfisical{})
	m.cacheDir = t.TempDir()
	still := func() error { return nil }
	ref := store.InfisicalRef{ServerID: "x", ProjectID: "p", Environment: "e", SecretPath: "/", Key: "K"}
	if err := m.writeCache(ref, "a", "one", still); err != nil {
		t.Fatal(err)
	}
	block := m.cachePath(ref, "b") + ".new"
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(block, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.writeCache(ref, "b", "two", still); err == nil {
		t.Fatal("written over a directory")
	}
	if v, err := m.readCache(ref); err != nil || v != "one" {
		t.Errorf("%q, %v", v, err)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	if err := m.writeCache(ref, "b", "two", still); err != nil {
		t.Fatal(err)
	}
	if v, err := m.readCache(ref); err != nil || v != "two" || len(m.answeredFiles(ref)) != 1 {
		t.Errorf("%q, %v, %v", v, err, m.answeredFiles(ref))
	}
	if err := m.writeCache(ref, "b", "three", func() error { return errChanged }); err == nil {
		t.Error("written for a registration that is gone")
	}
	if v, _ := m.readCache(ref); v != "two" {
		t.Errorf("%q", v)
	}
	// One left behind by a crash.
	old := m.cachePath(ref, "a")
	if err := os.WriteFile(old, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, time.Now(), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.readCache(ref); v != "two" {
		t.Errorf("the older value: %q", v)
	}
}
