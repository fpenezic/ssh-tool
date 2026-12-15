package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

// muteAfterAuthServer authenticates any password and then never answers a
// channel open: the server that used to hold a cancelled connect forever.
func muteAfterAuthServer(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				// Hold every channel open request unanswered.
				var held []ssh.NewChannel
				for ch := range chans {
					held = append(held, ch)
				}
				_ = held
				_ = sc.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

// Cancelling the attempt after the handshake must end it: the session
// channel request waits on the server otherwise.
func TestConnectCancelDuringChannelSetup(t *testing.T) {
	addr := muteAfterAuthServer(t)
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	user, pw := "u", "p"
	settings := &store.ResolvedSettings{
		Hostname:         host,
		Port:             uint16(port),
		Username:         &user,
		PasswordOverride: &pw,
		TerminalType:     "xterm-256color",
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		s, err := Connect(ctx, nil, nil, settings, nopSink{}, ssh.InsecureIgnoreHostKey(), nil, 5*time.Second, nil)
		if s != nil {
			s.Disconnect()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled connect still waiting on channel setup")
	}
}
