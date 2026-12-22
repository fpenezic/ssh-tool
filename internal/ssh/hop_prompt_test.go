package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// loginServer lets in one user:password, records every login it saw and
// serves direct-tcpip, so it can stand for a bastion and for a target.
type loginServer struct {
	host string
	port uint16

	mu   sync.Mutex
	seen []string
}

func (s *loginServer) logins() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

func startLoginServer(t *testing.T, user, pass string) *loginServer {
	return startLoginServerKI(t, user, pass, false)
}

// ki: the server takes keyboard-interactive too, as most sshd setups do.
func startLoginServerKI(t *testing.T, user, pass string, ki bool) *loginServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s := &loginServer{}
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		s.mu.Lock()
		s.seen = append(s.seen, m.User()+":"+string(pw))
		s.mu.Unlock()
		if m.User() == user && string(pw) == pass {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	if ki {
		cfg.KeyboardInteractiveCallback = func(m ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(a) != 1 {
				return nil, errors.New("denied")
			}
			return cfg.PasswordCallback(m, []byte(a[0]))
		}
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	n, _ := strconv.Atoi(port)
	s.host, s.port = host, uint16(n)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					var d struct {
						Host  string
						Port  uint32
						OHost string
						OPort uint32
					}
					if nc.ChannelType() != "direct-tcpip" || ssh.Unmarshal(nc.ExtraData(), &d) != nil {
						_ = nc.Reject(ssh.UnknownChannelType, "")
						continue
					}
					up, err := net.Dial("tcp", net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))))
					if err != nil {
						_ = nc.Reject(ssh.ConnectionFailed, err.Error())
						continue
					}
					ch, creqs, err := nc.Accept()
					if err != nil {
						_ = up.Close()
						continue
					}
					go ssh.DiscardRequests(creqs)
					go func() { _, _ = io.Copy(up, ch); _ = up.Close() }()
					go func() { _, _ = io.Copy(ch, up); _ = ch.Close() }()
				}
			}()
		}
	}()
	return s
}

// script answers prompts from a table keyed by what is asked, and records
// the order.
type script struct {
	mu    sync.Mutex
	asked []string
	reply func(hop PromptHop, username bool, round int) PromptReply
}

func (s *script) install(t *testing.T) {
	t.Helper()
	pu, pi, pj := UsernamePromptHook, InteractiveAuthHook, JumpPrefixHook
	t.Cleanup(func() { UsernamePromptHook, InteractiveAuthHook, JumpPrefixHook = pu, pi, pj })
	JumpPrefixHook = nil
	round := 0
	note := func(kind string, h PromptHop) int {
		s.mu.Lock()
		defer s.mu.Unlock()
		round++
		s.asked = append(s.asked, kind+" "+strconv.Itoa(h.Step)+"/"+strconv.Itoa(h.Steps)+" "+h.Name+" "+h.User)
		return round
	}
	UsernamePromptHook = func(_ context.Context, h PromptHop) (PromptReply, error) {
		return s.reply(h, true, note("user", h)), nil
	}
	InteractiveAuthHook = func(_ context.Context, h PromptHop, _, _ string, _ []InteractiveAuthPrompt) (PromptReply, error) {
		return s.reply(h, false, note("pass", h)), nil
	}
}

func jumpSpec(s *loginServer, name string, user *string, via *store.JumpHostSpec) *store.JumpHostSpec {
	return &store.JumpHostSpec{Hostname: s.host, Port: &s.port, Username: user, Name: name, SourceID: "id-" + name, Via: via}
}

// Two bastions with different logins and a target with a third: each hop
// asks for its own, in order, and says which one it is.
func TestConnectAsksEachHopForItsLogin(t *testing.T) {
	b1 := startLoginServer(t, "one", "pw1")
	b2 := startLoginServer(t, "two", "pw2")
	tg := startLoginServer(t, "three", "pw3")
	logins := map[string][2]string{"b1": {"one", "pw1"}, "b2": {"two", "pw2"}, "": {"three", "pw3"}}
	var saved []string
	sc := &script{reply: func(h PromptHop, username bool, _ int) PromptReply {
		l := logins[h.Name]
		if username {
			return PromptReply{User: l[0]}
		}
		return PromptReply{Answers: []string{l[1]}, Commit: func() { saved = append(saved, h.ConnectionID) }}
	}}
	sc.install(t)
	settings := &store.ResolvedSettings{Hostname: tg.host, Port: tg.port, TunnelOnly: true,
		JumpHost: jumpSpec(b1, "b1", nil, jumpSpec(b2, "b2", nil, nil))}
	sess, err := Connect(context.Background(), nil, nil, settings, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	sess.Disconnect()
	want := "user 1/2 b1 |pass 1/2 b1 one|user 2/2 b2 |pass 2/2 b2 two|user 0/0  |pass 0/0  three"
	if got := strings.Join(sc.asked, "|"); got != want {
		t.Errorf("asked\n %s\nwant\n %s", got, want)
	}
	if strings.Join(saved, ",") != "id-b1,id-b2," {
		t.Errorf("commits ran for %q", saved)
	}
	// No bastion saw another hop's login.
	for _, s := range []*loginServer{b1, b2, tg} {
		if len(s.logins()) != 1 {
			t.Errorf("a server saw %v, want its own login only", s.logins())
		}
	}
}

// The user changes the account at a password prompt: the hop is dialled
// again as that user with the password just typed, and only the last
// answer's commit runs. Through Connect and through the pool's dialer.
func TestPasswordPromptSwitchesUser(t *testing.T) {
	ana := "ana"
	for _, viaPool := range []bool{false, true} {
		b := startLoginServer(t, "marko", "right")
		var saved []string
		sc := &script{reply: func(h PromptHop, _ bool, round int) PromptReply {
			switch round {
			case 1:
				return PromptReply{User: "marko", Answers: []string{"typo"}, Commit: func() { saved = append(saved, "typo") }}
			case 2:
				if !h.Switched || h.User != "marko" {
					t.Errorf("second round asks as %q (switched %v)", h.User, h.Switched)
				}
				return PromptReply{Answers: []string{"right"}, Commit: func() { saved = append(saved, "right") }}
			}
			return PromptReply{Answers: []string{"unexpected"}}
		}}
		sc.install(t)
		settings := &store.ResolvedSettings{Hostname: "10.255.0.1", Port: 22, JumpHost: jumpSpec(b, "b1", &ana, nil)}
		var err error
		keyAsked := 0
		hostKey := func(string, net.Addr, ssh.PublicKey) error { keyAsked++; return nil }
		if viaPool {
			var cleanup func()
			_, cleanup, _, err = BuildJumpChainVia(WithPrompts(context.Background()), nil, nil, settings, hostKey, nil, 5*time.Second)
			cleanup()
		} else {
			settings = &store.ResolvedSettings{Hostname: b.host, Port: b.port, Username: &ana, TunnelOnly: true}
			var sess *Session
			sess, err = Connect(context.Background(), nil, nil, settings, nopSink{}, hostKey, nil, 5*time.Second, nil)
			if sess != nil {
				if u := sess.TargetClient().User(); u != "marko" {
					t.Errorf("signed in as %q", u)
				}
				sess.Disconnect()
			}
		}
		if err != nil {
			t.Fatalf("pool=%v: %v (server saw %v)", viaPool, err, b.logins())
		}
		if got := strings.Join(b.logins(), ","); got != "marko:typo,marko:right" {
			t.Errorf("pool=%v: server saw %s", viaPool, got)
		}
		if keyAsked != 1 {
			t.Errorf("pool=%v: asked about one host key %d times", viaPool, keyAsked)
		}
		if strings.Join(saved, ",") != "right" {
			t.Errorf("pool=%v: commits %v", viaPool, saved)
		}
	}
}

// Without WithPrompts (a batch run, a health check) a hop with no login is
// an error as before, never a prompt.
func TestJumpChainWithoutPromptsNeverAsks(t *testing.T) {
	b := startLoginServer(t, "one", "pw1")
	sc := &script{reply: func(PromptHop, bool, int) PromptReply { return PromptReply{User: "one", Answers: []string{"pw1"}} }}
	sc.install(t)
	settings := &store.ResolvedSettings{Hostname: "10.255.0.1", Port: 22, JumpHost: jumpSpec(b, "b1", nil, nil)}
	_, _, err := BuildJumpChain(nil, nil, settings, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no username") {
		t.Errorf("want the no username error, got %v", err)
	}
	if len(sc.asked) != 0 {
		t.Errorf("prompted: %v", sc.asked)
	}
}

// A server that takes both password and keyboard-interactive: cancelling at
// one method, or changing the account, must not move on to the other (it
// would ask again, or send the stored password of the account just left).
func TestPromptStopsTheOtherMethods(t *testing.T) {
	ana, stored := "ana", "stored"
	connect := func(b *loginServer, override *string) error {
		settings := &store.ResolvedSettings{Hostname: b.host, Port: b.port, Username: &ana, PasswordOverride: override, TunnelOnly: true}
		sess, err := Connect(context.Background(), nil, nil, settings, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil)
		if sess != nil {
			sess.Disconnect()
		}
		return err
	}
	for _, override := range []*string{nil, &stored} {
		b := startLoginServerKI(t, "marko", "right", true)
		asked := 0
		sc := &script{}
		sc.install(t)
		InteractiveAuthHook = func(context.Context, PromptHop, string, string, []InteractiveAuthPrompt) (PromptReply, error) {
			asked++
			return PromptReply{}, errors.New("cancelled by user")
		}
		if err := connect(b, override); err == nil || !strings.Contains(err.Error(), "cancelled by user") {
			t.Errorf("stored=%v: cancel reported as %v", override != nil, err)
		}
		if asked != 1 {
			t.Errorf("stored=%v: asked %d times after a cancel", override != nil, asked)
		}

		b = startLoginServerKI(t, "marko", "right", true)
		asked = 0
		InteractiveAuthHook = func(context.Context, PromptHop, string, string, []InteractiveAuthPrompt) (PromptReply, error) {
			asked++
			return PromptReply{User: "marko", Answers: []string{"right"}}, nil
		}
		if err := connect(b, override); err != nil {
			t.Errorf("stored=%v: switch: %v (server saw %v)", override != nil, err, b.logins())
		}
		if asked != 1 {
			t.Errorf("stored=%v: asked %d times for one switch", override != nil, asked)
		}
		want := "marko:right"
		if override != nil {
			want = "ana:stored,marko:right"
		}
		if got := strings.Join(b.logins(), ","); got != want {
			t.Errorf("server saw %s, want %s", got, want)
		}
	}
}

// A redial nobody started (WithoutPrompts) leaves its jump hosts quiet.
func TestConnectWithoutPromptsKeepsHopsQuiet(t *testing.T) {
	b, one := startLoginServer(t, "one", "pw1"), "one"
	for _, user := range []*string{nil, &one} {
		sc := &script{reply: func(PromptHop, bool, int) PromptReply { return PromptReply{User: "one", Answers: []string{"pw1"}} }}
		sc.install(t)
		settings := &store.ResolvedSettings{Hostname: "10.255.0.1", Port: 22, JumpHost: jumpSpec(b, "b1", user, nil)}
		if _, err := Connect(WithoutPrompts(context.Background()), nil, nil, settings, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil); err == nil {
			t.Error("connected without a login")
		}
		if len(sc.asked) != 0 {
			t.Errorf("a background redial asked: %v", sc.asked)
		}
	}
}

// After an account switch the typed password is offered before any key: a
// login by key would keep a password nobody checked.
func TestTypedLoginOffersThePasswordFirst(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	first := ""
	note := func(kind string) {
		if first == "" {
			first = kind
		}
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback:  func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { note("password"); return nil, nil },
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { note("key"); return nil, nil },
	}
	cfg.AddHostKey(signer)
	c1, c2, err := netPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	defer c2.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _, _ = ssh.NewServerConn(c2, cfg)
	}()
	m := &AuthMaterial{Signers: []ssh.Signer{signer}, Password: "other", TOTP: "JBSWY3DPEHPK3PXP"}
	_, _, _, err = ssh.NewClientConn(c1, "pipe", &ssh.ClientConfig{User: "marko", HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Auth: typedLoginMethods(m, &typedLogin{password: "typed"}, &hopLogin{})})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if first != "password" {
		t.Errorf("offered %s first", first)
	}
}

func netPipe() (net.Conn, net.Conn, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer ln.Close()
	a, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	b, err := ln.Accept()
	return a, b, err
}
