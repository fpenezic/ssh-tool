package main

import (
	"context"
	"crypto/ed25519"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/store"
)

func TestApplyNetbirdRoute(t *testing.T) {
	c := store.Connection{}
	applyNetbirdRoute(&c, &store.DynamicFolder{Provider: "hetzner", Config: map[string]any{"network_profile_id": "np1"}})
	if c.Overrides.NetworkProfileID != nil {
		t.Fatal("a cloud folder must keep the folder's own network")
	}
	applyNetbirdRoute(&c, nil)
	applyNetbirdRoute(&c, &store.DynamicFolder{Provider: "netbird", Config: map[string]any{"network_profile_id": "np1"}})
	if c.Overrides.NetworkProfileID == nil || *c.Overrides.NetworkProfileID != "np1" {
		t.Fatalf("netbird entry route = %v", c.Overrides.NetworkProfileID)
	}
}

func TestNetbirdHostKeyMatches(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := &App{db: db}
	newKey := func() gossh.PublicKey {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		k, err := gossh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	published, other := newKey(), newKey()
	line := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(published)))
	addFolder := func(provider string, raw string) {
		f, err := db.CreateFolder(store.NewFolder{Name: provider})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: provider, Config: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		if err := db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: provider + "-e", FolderID: f.ID, ExternalID: "x", Name: "x", Hostname: "x", Kind: "server", Raw: []byte(raw)}}); err != nil {
			t.Fatal(err)
		}
	}
	addFolder("netbird", `{"ip":"100.90.1.7","fqdn":"web.nb.example.com","ssh_host_key":"`+line+`"}`)
	// The same key on a cloud folder's entry is not a NetBird publication.
	addFolder("hetzner", `{"ip":"192.0.2.7","ssh_host_key":"`+line+`"}`)

	cases := []struct {
		host string
		key  gossh.PublicKey
		want bool
	}{
		{"100.90.1.7", published, true},
		{"Web.nb.example.com.", published, true},
		{"100.90.1.7", other, false},
		{"100.90.1.8", published, false},
		{"192.0.2.7", published, false},
	}
	for _, c := range cases {
		if got := a.netbirdHostKeyMatches(c.host, c.key); got != c.want {
			t.Errorf("%s: got %v, want %v", c.host, got, c.want)
		}
	}

	// The peer's sshd key was trusted first (ECDSA): the pin keeps that
	// type first and adds the NetBird server's own type after it.
	if err := db.UpsertKnownHost("100.90.1.7", 22, "ecdsa-sha2-nistp256", "AAAA", "SHA256:x"); err != nil {
		t.Fatal(err)
	}
	algos := a.makeAlgoLookup()("100.90.1.7", 22)
	if len(algos) < 2 || algos[0] != "ecdsa-sha2-nistp256" || !slices.Contains(algos, gossh.KeyAlgoED25519) {
		t.Fatalf("algos = %v", algos)
	}
	if err := db.UpsertKnownHost("192.0.2.7", 22, "ecdsa-sha2-nistp256", "AAAA", "SHA256:x"); err != nil {
		t.Fatal(err)
	}
	if algos := a.makeAlgoLookup()("192.0.2.7", 22); slices.Contains(algos, gossh.KeyAlgoED25519) {
		t.Fatalf("a non-NetBird host got the NetBird key type: %v", algos)
	}
}

type listenDialer struct{}

func (listenDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func TestSSHVersionLine(t *testing.T) {
	serve := func(greeting string) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte(greeting))
			time.Sleep(200 * time.Millisecond)
			c.Close()
		}()
		return sshVersionLine(context.Background(), listenDialer{}, ln.Addr().String())
	}
	if got := serve("SSH-2.0-NetBird-0.80.0 NetBird-JWT-Required\r\n"); !strings.Contains(got, netbirdJWTMarker) {
		t.Fatalf("JWT server line = %q", got)
	}
	if got := serve("hello there\r\nSSH-2.0-OpenSSH_9.6\r\n"); got != "SSH-2.0-OpenSSH_9.6" {
		t.Fatalf("line after a banner = %q", got)
	}
	if got := serve("not ssh"); got != "" {
		t.Fatalf("no version line = %q", got)
	}
}
