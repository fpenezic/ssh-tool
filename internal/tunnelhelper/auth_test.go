package tunnelhelper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a fake helper: TestMain hands control to
// fakeHelper when the env var names a mode.
func TestMain(m *testing.M) {
	if mode := os.Getenv("TUNNELHELPER_FAKE"); mode != "" {
		fakeHelper(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeHelper(mode string) {
	out := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	switch mode {
	case "cert":
		out(map[string]string{"event": "error", "error": "not trusted", "cert_pin": "pin-sha256:AAAA", "cert_subject": "CN=vpn.example.com"})
		return
	case "session":
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		out(map[string]any{"event": "session", "cookie": "c00kie=="})
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var c struct{ Cmd string }
			_ = json.Unmarshal(sc.Bytes(), &c)
			if c.Cmd == "detach" {
				_ = os.WriteFile(os.Getenv("TUNNELHELPER_MARK"), []byte("detach"), 0o600)
				return
			}
		}
		_ = os.WriteFile(os.Getenv("TUNNELHELPER_MARK"), []byte("eof"), 0o600)
	case "peers": // a peers list next to the status count, then an update
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		out(map[string]any{"event": "status", "peers": 2})
		out(map[string]any{"event": "peers", "list": []map[string]any{{"name": "web", "ip": "100.90.1.7"}}})
		out(map[string]any{"event": "peers", "list": "not a list"})
		out(map[string]any{"event": "peers", "list": []map[string]any{{"name": "web"}, {"name": "db"}}})
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
		}
	case "signin": // a browser sign-in: identity, its end, two renewals, then the end
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "open_url", "url": "https://login.example.com/"})
		out(map[string]any{"event": "identity", "key": "the-key"})
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		out(map[string]any{"event": "login", "expires": 100})
		sc := bufio.NewScanner(os.Stdin)
		n := 0
		for sc.Scan() {
			var c struct{ Cmd, ID string }
			if json.Unmarshal(sc.Bytes(), &c) != nil || c.Cmd != "login" {
				continue
			}
			if n++; n == 1 {
				out(map[string]any{"event": "login", "id": c.ID, "expires": 200})
				continue
			}
			out(map[string]any{"event": "login", "id": c.ID, "error": "another user"})
			out(map[string]any{"event": "login", "expired": true})
			out(map[string]any{"event": "error", "error": "the sign-in has expired"})
			return
		}
	case "signin-fails": // the user signs in, and the start fails afterwards
		out(map[string]any{"event": "open_url", "url": "https://login.example.com/"})
		for os.Getenv("TUNNELHELPER_MARK") != "" {
			if _, err := os.Stat(os.Getenv("TUNNELHELPER_MARK")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		out(map[string]any{"event": "login", "expires": 0})
		out(map[string]any{"event": "error", "error": "waits for approval"})
	case "token": // answers ssh_token: the first after a login page, the second refused
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		sc := bufio.NewScanner(os.Stdin)
		n := 0
		for sc.Scan() {
			var c struct{ Cmd, ID string }
			_ = json.Unmarshal(sc.Bytes(), &c)
			if c.Cmd != "ssh_token" {
				continue
			}
			n++
			if n == 1 {
				out(map[string]any{"event": "open_url", "url": "https://idp.example.com/authorize"})
				out(map[string]any{"event": "ssh_token", "id": "other", "token": "not-yours"})
				out(map[string]any{"event": "ssh_token", "id": c.ID, "token": "jwt-1"})
			} else {
				out(map[string]any{"event": "ssh_token", "id": c.ID, "error": "login refused"})
				return // and exit: a third request must not hang
			}
		}
	case "browser": // a browser login that fails
		out(map[string]any{"event": "open_url", "url": "https://vpn.example.com/saml"})
		out(map[string]string{"event": "error", "error": "browser login failed"})
		return
	case "hang": // a login nobody answers
		out(map[string]any{"event": "auth", "id": "1", "message": "OTP?",
			"fields": []map[string]string{{"key": "otp", "name": "otp", "label": "OTP:", "kind": "password"}}})
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
		}
	case "bigline": // an info event past bufio's default 64 KiB line
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "info", "info": map[string]any{"banner": strings.Repeat("x", 300<<10)}})
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
		}
	case "auth":
		out(map[string]any{"event": "auth", "id": "1", "message": "Please enter your OTP password.",
			"fields": []map[string]string{{"key": "main:password:1", "name": "password", "label": "Password:", "kind": "password"}}})
		sc := bufio.NewScanner(os.Stdin)
		if !sc.Scan() {
			return
		}
		var c struct {
			Cmd    string            `json:"cmd"`
			ID     string            `json:"id"`
			Values map[string]string `json:"values"`
		}
		_ = json.Unmarshal(sc.Bytes(), &c)
		if c.Cmd != "auth" || c.Values["main:password:1"] != "123456" {
			out(map[string]string{"event": "error", "error": "authentication failed"})
			return
		}
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		out(map[string]any{"event": "info", "info": map[string]any{"mtu": 1340}})
		out(map[string]any{"event": "ready", "socks": ln.Addr().String(), "protocol": 1})
		for sc.Scan() { // until stdin closes
		}
	}
}

func fakeSpawn(t *testing.T, mode string, opts Options) (*Proc, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return spawn("p1", "fake", exe, []string{"-test.run=^$"}, []string{"TUNNELHELPER_FAKE=" + mode}, opts)
}

// closeFake is the stdin-EOF shutdown without the manager's reaper.
func closeFake(p *Proc) {
	_ = p.stdin.Close()
	_ = p.cmd.Wait()
}

func TestAuthChallengeRelayed(t *testing.T) {
	var got AuthChallenge
	p, err := fakeSpawn(t, "auth", Options{
		ReadyTimeout: 20 * time.Second,
		OnAuth: func(p *Proc, ch AuthChallenge) {
			got = ch
			_ = p.Answer(ch.ID, map[string]string{"main:password:1": "123456"})
		},
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer closeFake(p)
	if got.Message != "Please enter your OTP password." || len(got.Fields) != 1 || got.Fields[0].Kind != "password" {
		t.Fatalf("challenge = %+v", got)
	}
	var info struct{ MTU int }
	if err := json.Unmarshal(p.Info(), &info); err != nil || info.MTU != 1340 {
		t.Fatalf("info = %s (%v)", p.Info(), err)
	}
}

func TestAuthWithoutHandlerFails(t *testing.T) {
	if p, err := fakeSpawn(t, "auth", Options{ReadyTimeout: 20 * time.Second}); err == nil {
		closeFake(p)
		t.Fatal("a challenge with no handler must fail the spawn")
	}
}

func TestUntrustedCertCarriesPin(t *testing.T) {
	_, err := fakeSpawn(t, "cert", Options{})
	var ce *CertUntrustedError
	if !errors.As(err, &ce) || ce.Pin != "pin-sha256:AAAA" || ce.Subject != "CN=vpn.example.com" {
		t.Fatalf("err = %v", err)
	}
}

// The session cookie reaches OnSession, and Detach ends the helper with
// the detach command, not the stdin EOF that would log out.
func TestSessionCookieAndDetach(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mark := t.TempDir() + "/mark"
	cookies := make(chan string, 1)
	m := NewManager(nil)
	_, err = m.EnsureWith("p1", "fake", exe, []string{"-test.run=^$"},
		[]string{"TUNNELHELPER_FAKE=session", "TUNNELHELPER_MARK=" + mark},
		Options{ReadyTimeout: 20 * time.Second, OnSession: func(c string) { cookies <- c }})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	select {
	case c := <-cookies:
		if c != "c00kie==" {
			t.Fatalf("cookie = %q", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no session event")
	}
	start := time.Now()
	m.Detach("p1")
	if b, _ := os.ReadFile(mark); string(b) != "detach" {
		t.Fatalf("helper saw %q, want detach", b)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("detach took %s", time.Since(start))
	}
	if m.Get("p1") != nil {
		t.Fatal("detached helper still listed")
	}
}

// A start that failed after a login form is a LoginError (a retry is
// another login); one that failed before any form, or on the certificate
// or an unreachable gateway, is not.
func TestLoginErr(t *testing.T) {
	plain := errors.New("login cancelled")
	var le *LoginError
	if err := loginErr(plain, true, false); !errors.As(err, &le) || err.Error() != "login cancelled" {
		t.Fatalf("after a form: %v", err)
	}
	if err := loginErr(plain, false, false); errors.As(err, &le) {
		t.Fatalf("no form: %v", err)
	}
	if err := loginErr(&CertUntrustedError{Msg: "x"}, true, false); errors.As(err, &le) {
		t.Fatalf("certificate: %v", err)
	}
	if err := loginErr(&UnreachableError{Msg: "x"}, true, false); errors.As(err, &le) {
		t.Fatalf("unreachable: %v", err)
	}
}

// A refused login comes back as a LoginError; a helper that fails before
// any form does not.
func TestRefusedLoginIsLoginError(t *testing.T) {
	_, err := fakeSpawn(t, "auth", Options{
		ReadyTimeout: 20 * time.Second,
		OnAuth: func(p *Proc, ch AuthChallenge) {
			_ = p.Answer(ch.ID, map[string]string{"main:password:1": "wrong"})
		},
	})
	var le *LoginError
	if !errors.As(err, &le) {
		t.Fatalf("refused login: %T %v", err, err)
	}
	if _, err := fakeSpawn(t, "cert", Options{ReadyTimeout: 20 * time.Second}); errors.As(err, &le) {
		t.Fatalf("certificate error marked as a login: %v", err)
	}
}

// A login nobody answers until the ready timeout, and a browser login that
// fails, are LoginErrors too.
func TestUnansweredAndBrowserLoginAreLoginErrors(t *testing.T) {
	var le *LoginError
	_, err := fakeSpawn(t, "hang", Options{ReadyTimeout: 2 * time.Second, OnAuth: func(*Proc, AuthChallenge) {}})
	if !errors.As(err, &le) {
		t.Fatalf("unanswered login: %T %v", err, err)
	}
	_, err = fakeSpawn(t, "browser", Options{ReadyTimeout: 20 * time.Second, OnOpenURL: func(string) {}})
	if !errors.As(err, &le) {
		t.Fatalf("browser login: %T %v", err, err)
	}
}

func TestPeersEvent(t *testing.T) {
	calls := make(chan struct{}, 4)
	p, err := fakeSpawn(t, "peers", Options{ReadyTimeout: 20 * time.Second, OnPeers: func(*Proc) { calls <- struct{}{} }})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer closeFake(p)
	for i := 0; i < 2; i++ {
		select {
		case <-calls:
		case <-time.After(10 * time.Second):
			t.Fatalf("OnPeers called %d times, want 2", i)
		}
	}
	var list []struct{ Name string }
	if err := json.Unmarshal(p.PeerList(), &list); err != nil || len(list) != 2 || list[1].Name != "db" {
		t.Fatalf("peer list = %s (%v)", p.PeerList(), err)
	}
	p.mu.Lock()
	n := p.peers
	p.mu.Unlock()
	if n != 2 {
		t.Fatalf("status count = %d, want 2", n)
	}
}

func TestSSHToken(t *testing.T) {
	opened := make(chan string, 1)
	p, err := fakeSpawn(t, "token", Options{ReadyTimeout: 20 * time.Second, OnOpenURL: func(u string) { opened <- u }})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer closeFake(p)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if tok, err := p.SSHToken(ctx); err != nil || tok != "jwt-1" {
		t.Fatalf("first token = %q, %v", tok, err)
	}
	select {
	case u := <-opened:
		if u != "https://idp.example.com/authorize" {
			t.Fatalf("opened %q", u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login page not opened")
	}
	if _, err := p.SSHToken(ctx); err == nil || !strings.Contains(err.Error(), "login refused") {
		t.Fatalf("second token error = %v", err)
	}
	// The helper exited after that answer: a new request fails fast.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := p.SSHToken(ctx)
		if err != nil && ctx.Err() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request to an exited helper did not fail")
		}
	}
}

func TestBrowserSignIn(t *testing.T) {
	m := NewManager(nil)
	defer m.StopAll()
	identity, states := "", make(chan LoginState, 8)
	p, err := m.EnsureWith("p", "lab", os.Args[0], nil, []string{"TUNNELHELPER_FAKE=signin"}, Options{
		OnIdentity: func(k string) { identity = k },
		OnLogin:    func(l LoginState) { states <- l },
	})
	if err != nil {
		t.Fatal(err)
	}
	if identity != "the-key" { // stored before the tunnel counts as up
		t.Errorf("identity %q", identity)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Login(ctx); err != nil {
		t.Errorf("renewal: %v", err)
	}
	if err := p.Login(ctx); err == nil || err.Error() != "another user" {
		t.Errorf("refused renewal: %v", err)
	}
	for i, want := range []LoginState{{Expires: 100}, {Expires: 200}, {Expired: true}} {
		select {
		case got := <-states:
			if got != want {
				t.Errorf("state %d: %+v, want %+v", i, got, want)
			}
		case <-ctx.Done():
			t.Fatalf("state %d did not come", i)
		}
	}
	if err := p.Login(ctx); err == nil {
		t.Error("a helper that ended takes no renewal")
	}
}

// Stop during a start says so, not that the helper failed.
func TestStopWhileStarting(t *testing.T) {
	m := NewManager(nil)
	started, asked := make(chan error, 1), make(chan struct{})
	go func() {
		_, err := m.EnsureWith("p", "lab", os.Args[0], nil, []string{"TUNNELHELPER_FAKE=hang"},
			Options{OnAuth: func(*Proc, AuthChallenge) { close(asked) }})
		started <- err
	}()
	select {
	case <-asked: // the login is open
	case <-time.After(5 * time.Second):
		t.Fatal("the helper did not start")
	}
	m.Stop("p")
	select {
	case err := <-started:
		var le *LoginError
		if err == nil || !strings.Contains(err.Error(), "stopped while starting") || !errors.As(err, &le) {
			t.Errorf("err = %v", err) // a login left open still holds background starts
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the start went on")
	}
}

// A Stop that comes while the start is still being prepared counts: nothing
// is spawned.
func TestStopBeforeSpawn(t *testing.T) {
	m := NewManager(nil)
	var ps *pendingSpawn
	_, err := m.EnsureWith("p", "lab", os.Args[0], nil, []string{"TUNNELHELPER_FAKE=peers"}, Options{
		Before: func() ([]string, error) {
			m.mu.Lock()
			ps = m.starting["p"]
			m.mu.Unlock()
			go m.Stop("p") // it waits for this start to end
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
				m.mu.Lock()
				stopped := m.starting["p"].stopped
				m.mu.Unlock()
				if stopped {
					break
				}
			}
			return nil, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "stopped while starting") {
		t.Errorf("err = %v", err)
	}
	if ps.proc != nil || m.Get("p") != nil {
		t.Error("the helper ran")
	}
	refused := errors.New("too old")
	if _, err := m.EnsureWith("p", "lab", os.Args[0], nil, nil, Options{Before: func() ([]string, error) { return nil, refused }}); !errors.Is(err, refused) {
		t.Errorf("a failed check: %v", err)
	}
}

// Signed in, and failed for something else: not a login nobody finished. The
// page can be asked for again while it is waited for.
func TestStartFailsAfterSignIn(t *testing.T) {
	defer func(d time.Duration) { pageAgainAfter = d }(pageAgainAfter)
	pageAgainAfter = 0
	m := NewManager(nil)
	mark := t.TempDir() + "/signed-in"
	shown := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		_, err := m.EnsureWith("p", "lab", os.Args[0], nil, []string{"TUNNELHELPER_FAKE=signin-fails", "TUNNELHELPER_MARK=" + mark},
			Options{OnOpenURL: func(u string) { shown <- u }})
		done <- err
	}()
	first := <-shown
	m.ShowLoginPage("p")
	if again := <-shown; again != first {
		t.Errorf("shown again: %q, first %q", again, first)
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := <-done
	var le *LoginError
	if err == nil || err.Error() != "waits for approval" || errors.As(err, &le) {
		t.Errorf("err = %#v", err)
	}
	m.ShowLoginPage("p") // nothing waits any more
	if len(shown) != 0 {
		t.Error("a page with nobody waiting for it")
	}
}

func TestBlock(t *testing.T) {
	m := NewManager(nil)
	defer m.StopAll()
	start := func() error {
		_, err := m.EnsureWith("p", "lab", os.Args[0], nil, []string{"TUNNELHELPER_FAKE=peers"}, Options{})
		return err
	}
	one, two := m.Block("p"), m.Block("p")
	one()
	one() // counts once
	if err := start(); err == nil {
		t.Error("started while its state is taken away")
	}
	two()
	if err := start(); err != nil {
		t.Errorf("released: %v", err)
	}
}
