package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// One session asks for a remote forward and its server falls silent. Another
// session's start of the same forward does not hold its connect, and the forward
// comes up there once the first session is gone.
func TestForwardStartsAfterASilentSession(t *testing.T) {
	for _, stop := range []string{"", "stopped", "deleted", "edited"} {
		a := sessionEndApp(t) // here, it sets things for the whole package
		t.Run("the user "+stop, func(t *testing.T) { t.Parallel(); forwardAfterSilence(t, a, stop) })
	}
}

func forwardAfterSilence(t *testing.T, a *App, stop string) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := gossh.NewSignerFromKey(priv)
	cfg := &gossh.ServerConfig{PasswordCallback: func(gossh.ConnMetadata, []byte) (*gossh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var asked atomic.Int32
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
				go func() {
					for range chans {
					}
				}()
				for r := range reqs {
					if r.Type == "tcpip-forward" && asked.Add(1) == 1 {
						time.AfterFunc(6*time.Second, func() { _ = c.Close() })
						continue
					}
					if r.WantReply {
						_ = r.Reply(true, nil)
					}
				}
			}()
		}
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	key := signer.PublicKey()
	if err := a.db.UpsertKnownHost("127.0.0.1", int(port), key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()), gossh.FingerprintSHA256(key)); err != nil {
		t.Fatal(err)
	}
	cred := dbTestCred(t, a, "u", "p")
	c, err := a.db.CreateConnection(store.NewConnection{Name: "x", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, AuthRef: &cred}})
	if err != nil {
		t.Fatal(err)
	}
	host, rport := "localhost", uint16(8080)
	spec, err := a.db.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "remote", LocalPort: &rport, RemoteHost: &host, RemotePort: &rport})
	if err != nil {
		t.Fatal(err)
	}
	open := func() *sshlayer.Session {
		res, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", true, false, launchOpts{})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := a.pool.Get(res.SessionID)
		s.SetOnClose(func(id string) { a.pool.Remove(id) })
		return s
	}
	first, second := open(), open()
	defer second.Disconnect()
	go func() { _, _ = a.startForwardFor(first, spec, true) }()
	for end := time.Now().Add(5 * time.Second); asked.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the first session did not ask for it")
		}
	}
	if _, err := a.startForwardFor(second, spec, true); !errors.Is(err, sshlayer.ErrForwardStarting) {
		t.Fatalf("the second start: %v", err)
	}
	want := rport
	if stop == "edited" {
		want = 9090
		if _, err := a.db.UpdatePortForward(store.UpdatePortForward{ID: spec.ID, LocalPort: &want}); err != nil {
			t.Fatal(err)
		}
	} else if stop != "" { // while it waits: it must not come up
		if stop == "stopped" {
			err = a.ForwardsStop(spec.ID)
		} else {
			err = a.db.DeletePortForward(spec.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Second)
		if n := len(a.forwards.List("")); n != 0 {
			t.Errorf("%d forwards run", n)
		}
		return
	}
	for end := time.Now().Add(8 * time.Second); len(a.forwards.List(second.ID)) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it runs nowhere")
		}
	}
	if st := a.forwards.List(second.ID)[0]; st.LocalPort != want {
		t.Errorf("port %d, want %d", st.LocalPort, want)
	}
	a.forwards.StopAllForSession(second.ID)
}
