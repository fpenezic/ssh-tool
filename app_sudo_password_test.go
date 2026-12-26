package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// hostA is a server where every command fails, except that a "sudo -S -p" one prompts and
// reports the line it is given.
func hostA(t *testing.T) (int, gossh.PublicKey, chan string) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := gossh.NewSignerFromKey(priv)
	got := make(chan string, 4)
	cfg := &gossh.ServerConfig{PasswordCallback: func(gossh.ConnMetadata, []byte) (*gossh.Permissions, error) { return nil, nil }}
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
			go func() {
				_, chans, reqs, err := gossh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go gossh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rq, _ := nc.Accept()
					go func() {
						for r := range rq {
							if r.Type != "exec" {
								_ = r.Reply(false, nil)
								continue
							}
							var p struct{ Cmd string }
							_ = gossh.Unmarshal(r.Payload, &p)
							_ = r.Reply(true, nil)
							if _, rest, ok := strings.Cut(p.Cmd, "sudo -S -p '"); ok {
								prompt, _, _ := strings.Cut(rest, "'")
								_, _ = ch.Stderr().Write([]byte(prompt))
								l, _ := bufio.NewReader(ch).ReadString('\n')
								got <- strings.TrimSpace(l)
							}
							_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ S uint32 }{1}))
							ch.Close()
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, signer.PublicKey(), got
}

// An open session gets no password once its connection leads elsewhere.
func TestSudoPasswordStaysWithItsServer(t *testing.T) {
	for _, tc := range []struct {
		name           string
		edit, credUser bool
	}{{"not edited", false, false}, {"not edited, user from credential", false, true}, {"edited to B", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			a := newDbTestApp(t)
			a.sessionMeta = map[string]sessionMetaEntry{}
			a.pool = sshlayer.NewPool()
			a.connectCancels = map[string]*connectCancel{}
			a.forwards = sshlayer.NewForwardPool()
			p, key, got := hostA(t)
			if err := a.db.UpsertKnownHost("127.0.0.1", p, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()), gossh.FingerprintSHA256(key)); err != nil {
				t.Fatal(err)
			}
			port, user := uint16(p), "ops"
			ov := store.InheritableSettings{Port: &port, Username: &user}
			if tc.credUser {
				id := dbTestCred(t, a, "ops", "dummy-A")
				ov.Username, ov.AuthRef = nil, &id
			}
			c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "127.0.0.1", Overrides: ov})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.credUser {
				if err := a.SetConnectionPassword(c.ID, "dummy-A"); err != nil {
					t.Fatal(err)
				}
			}
			// The real connect path (tunnel flag: no shell needed here).
			res, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", true, false, launchOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if sess, ok := a.pool.Get(res.SessionID); ok {
				sess.SetOnClose(func(string) {}) // the rest of the app is not here
				defer sess.Disconnect()
			}
			if tc.edit {
				b := "b.example.com"
				if _, err := a.ConnectionsUpdate(ConnectionsUpdateInput{ID: c.ID, Hostname: &b}); err != nil {
					t.Fatal(err)
				}
				if err := a.SetConnectionPassword(c.ID, "dummy-B"); err != nil {
					t.Fatal(err)
				}
			}
			id, err := a.LogTailStart(LogTailStartInput{SessionID: res.SessionID, Kind: "file", Path: "/var/log/x", Lines: 5, UseSavedPassword: true})
			if err != nil {
				t.Fatal(err)
			}
			defer a.LogTailStop(id)
			want := "dummy-A"
			if tc.edit {
				want = ""
			}
			if pass := a.resolveSudoCandidate(res.SessionID); pass != want {
				t.Errorf("for a service action: %q, want %q", pass, want)
			}
			for i := 0; i < 1000; i++ {
				select {
				case s := <-got:
					if s != want {
						t.Errorf("the server received %q, want %q", s, want)
					}
					return
				case <-time.After(5 * time.Millisecond):
				}
				a.logtailMu.Lock()
				h := a.logtails[id]
				a.logtailMu.Unlock()
				if ev, _ := h.State(); tc.edit && ev == "needs_password" {
					return
				}
			}
			t.Error("neither a password nor a question")
		})
	}
}
