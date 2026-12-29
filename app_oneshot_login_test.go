package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// loginServer lets in the one user/password it is given, notes every login
// it is offered, and passes TCP channels on (a jump host).
type loginServer struct {
	port int
	mu   sync.Mutex
	seen []string
}

func (s *loginServer) offered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.seen...)
}

func startLoginServer(t *testing.T, a *App, user, pass string) *loginServer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := gossh.NewSignerFromKey(priv)
	ls := &loginServer{}
	cfg := &gossh.ServerConfig{PasswordCallback: func(c gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
		ls.mu.Lock()
		ls.seen = append(ls.seen, c.User()+"/"+string(pw))
		ls.mu.Unlock()
		if c.User() == user && string(pw) == pass {
			return nil, nil
		}
		return nil, net.ErrClosed
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveJumpConn(c, cfg)
		}
	}()
	ls.port = ln.Addr().(*net.TCPAddr).Port
	key := signer.PublicKey()
	if err := a.db.UpsertKnownHost("127.0.0.1", ls.port, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()), gossh.FingerprintSHA256(key)); err != nil {
		t.Fatal(err)
	}
	return ls
}

func serveJumpConn(c net.Conn, cfg *gossh.ServerConfig) {
	_, chans, reqs, err := gossh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go gossh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == "session" { // a shell that says nothing
			_, rq, _ := nc.Accept()
			go func() {
				for r := range rq {
					_ = r.Reply(true, nil)
				}
			}()
			continue
		}
		if nc.ChannelType() != "direct-tcpip" {
			_ = nc.Reject(gossh.Prohibited, "no")
			continue
		}
		var p struct {
			Host  string
			Port  uint32
			OHost string
			OPort uint32
		}
		_ = gossh.Unmarshal(nc.ExtraData(), &p)
		up, err := net.Dial("tcp", net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port))))
		if err != nil {
			_ = nc.Reject(gossh.ConnectionFailed, "dial")
			continue
		}
		ch, rq, _ := nc.Accept()
		go gossh.DiscardRequests(rq)
		go func() { _, _ = io.Copy(ch, up); ch.Close() }()
		go func() { _, _ = io.Copy(up, ch); up.Close() }()
	}
}

func oneShotTestApp(t *testing.T) *App {
	a := newDbTestApp(t)
	a.sessionMeta = map[string]sessionMetaEntry{}
	a.pool = sshlayer.NewPool()
	a.connectCancels = map[string]*connectCancel{}
	a.forwards = sshlayer.NewForwardPool()
	return a
}

// A login given for one connect goes to the server alone: a jump host with
// none of its own keeps the connection's saved one, on the saved-connection
// path and on the inventory one.
func TestOneShotLoginStaysOffTheJumpHost(t *testing.T) {
	for _, synthetic := range []bool{false, true} {
		for _, userOnly := range []bool{false, true} {
			t.Run(map[bool]string{false: "saved", true: "inventory"}[synthetic]+map[bool]string{false: "", true: ", user from the credentials"}[userOnly], func(t *testing.T) {
				a := oneShotTestApp(t)
				jump := startLoginServer(t, a, "ops", "saved-pw")
				target := startLoginServer(t, a, "tmp", "tmp-pw")
				savedCred, tmpCred := dbTestCred(t, a, "ops", "saved-pw"), dbTestCred(t, a, "tmp", "tmp-pw")
				jp, tp, user := uint16(jump.port), uint16(target.port), "ops"
				ov := store.InheritableSettings{Port: &tp, AuthRef: &savedCred,
					JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{Hostname: "127.0.0.1", Port: &jp}}}
				oneUser := ""
				if !userOnly {
					ov.Username, oneUser = &user, "tmp"
				}
				var res *SshConnectResult
				var err error
				if synthetic {
					c := store.Connection{ID: "quick:t", Name: "web", Hostname: "127.0.0.1", Overrides: ov}
					res, err = a.connectSynthetic(context.Background(), c, nil, "web", "127.0.0.1", tmpCred, oneUser, "", launchOpts{}, func(_ string, s *store.ResolvedSettings) {
						if s.Username == nil || *s.Username != "tmp" {
							t.Errorf("audited user %v, want tmp", s.Username)
						}
					})
				} else {
					c, cerr := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "127.0.0.1", Overrides: ov})
					if cerr != nil {
						t.Fatal(cerr)
					}
					res, err = a.sshConnectWith(context.Background(), c.ID, tmpCred, oneUser, "", true, false, launchOpts{})
				}
				if err != nil {
					t.Error(err)
				} else {
					if sess, ok := a.pool.Get(res.SessionID); ok {
						sess.SetOnClose(func(string) {})
						defer sess.Disconnect()
					}
				}
				for _, l := range jump.offered() {
					if l != "ops/saved-pw" {
						t.Errorf("the jump host was offered %q", l)
					}
				}
				if got := target.offered(); len(got) == 0 || got[0] != "tmp/tmp-pw" {
					t.Errorf("the server was offered %v", got)
				}
			})
		}
	}
}

// A password typed for a user picked for one connect is not the
// connection's: Save does not store it.
func TestOneShotUserSavesNoPassword(t *testing.T) {
	prev := sshlayer.InteractiveAuthHook
	defer func() { sshlayer.InteractiveAuthHook = prev }()
	for _, oneUser := range []string{"", "root"} {
		a := oneShotTestApp(t)
		a.ctx, a.pendingAuthPrompts = context.Background(), map[string]chan authPromptReply{}
		sshlayer.InteractiveAuthHook = a.promptInteractiveAuth
		signsIn := "ops"
		if oneUser != "" {
			signsIn = oneUser
		}
		srv := startLoginServer(t, a, signsIn, "typed")
		port, user := uint16(srv.port), "ops"
		c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, Username: &user}})
		if err != nil {
			t.Fatal(err)
		}
		answerNext(a, "typed", "save", signsIn)
		res, err := a.sshConnectWith(context.Background(), c.ID, "", oneUser, "", true, false, launchOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if sess, ok := a.pool.Get(res.SessionID); ok {
			sess.SetOnClose(func(string) {})
			defer sess.Disconnect()
		}
		if got, want := a.GetConnectionHasPassword(c.ID), oneUser == ""; got != want {
			t.Errorf("one-time user %q: password saved %v, want %v", oneUser, got, want)
		}
	}
}

// What is kept for a host nobody can see now does not hold a credential back.
func TestDeleteCredentialOfUnlistedHost(t *testing.T) {
	a := newDbTestApp(t)
	cred := dbTestCred(t, a, "ops", "pw")
	f, err := a.db.CreateFolder(store.NewFolder{Name: "Cluster"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "hetzner"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetDynamicEntryPref(store.DynamicEntryPref{FolderID: f.ID, ExternalID: "42", CredentialID: cred}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: "e1", ExternalID: "42", Name: "web-1"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.CredentialsDelete(cred); err == nil {
		t.Fatal("deleted while a listed host uses it")
	}
	if err := a.db.ReplaceDynamicEntries(f.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.CredentialsDelete(cred); err != nil {
		t.Error(err)
	}
}
