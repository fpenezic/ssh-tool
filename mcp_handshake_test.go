//go:build !android && !ios

package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMcpGreeting(t *testing.T) {
	for name, tc := range map[string]struct {
		bridge, app string
		ok          bool
	}{"same token": {"t1", "t1", true}, "another token": {"t1", "t2", false}, "app without one": {"t1", "", false}} {
		c, s := net.Pipe()
		let := make(chan bool, 1)
		go func() {
			br := bufio.NewReader(s)
			ok := mcpGreetBridge(s, br, tc.app)
			if ok {
				_, _ = io.WriteString(s, "hello\n")
			} else {
				_ = s.Close()
			}
			let <- ok
		}()
		br, err := mcpGreetApp(c, tc.bridge)
		if err == nil {
			if l, _ := br.ReadString('\n'); l != "hello\n" {
				t.Errorf("%s: first line %q", name, l)
			}
		}
		_ = c.Close()
		if got := <-let; got != tc.ok || (err == nil) != tc.ok {
			t.Errorf("%s: let in %v, bridge says %v", name, got, err)
		}
	}
	// A bridge from before.
	c, s := net.Pipe()
	defer c.Close()
	go func() { _, _ = io.WriteString(c, "t1\n") }()
	if !mcpGreetBridge(s, bufio.NewReader(s), "t1") {
		t.Error("the bare token is refused")
	}
}

// The bridge gives nothing away to who has the app's old port, and a stopped
// app leaves no address behind.
func TestMcpBridgeAndStrangers(t *testing.T) {
	useTempDataDir(t)
	if runtime.GOOS == "darwin" { // a socket's path has at most 104 bytes
		dir, err := os.MkdirTemp("/tmp", "mcp")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		t.Setenv("HOME", dir)
	}
	a := newActivityTestApp(t)
	a.ctx = context.Background()
	if err := os.MkdirAll(filepath.Dir(mcpTCPPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"mcp_bridge_enabled", "mcp_bridge_tcp"} {
		if err := a.db.SetSetting(k, "1"); err != nil {
			t.Fatal(err)
		}
	}
	a.startMcpListener()
	c, err := dialMcp()
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	a.stopMcpListener()
	for _, p := range []string{mcpTCPPath(), mcpLocalTokenPath(), mcpSocketPath()} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is left", filepath.Base(p))
		}
	}

	// The files of the next instance, which started before this one stopped.
	a.startMcpListener()
	for _, p := range []string{mcpTCPPath(), mcpLocalTokenPath()} {
		if err := os.WriteFile(p, []byte("next"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.stopMcpListener()
	for _, p := range []string{mcpTCPPath(), mcpLocalTokenPath(), mcpSocketPath()} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s of the next instance is gone", filepath.Base(p))
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.WriteFile(mcpTCPPath(), []byte(ln.Addr().String()+"\nthe-token"), 0o600); err != nil { // as after a crash
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		s, err := ln.Accept()
		if err != nil {
			return
		}
		defer s.Close()
		_ = s.SetDeadline(time.Now().Add(5 * time.Second))
		line, _ := bufio.NewReader(s).ReadString('\n')
		_, _ = io.WriteString(s, "made up\n")
		rest, _ := io.ReadAll(s)
		got <- line + string(rest)
	}()
	if c, err := dialMcp(); err == nil {
		_ = c.Close()
		t.Error("the bridge took a stranger for the app")
	}
	if s := <-got; strings.Contains(s, "the-token") || strings.Count(s, "\n") != 1 {
		t.Errorf("the stranger got %q", s)
	}
}
