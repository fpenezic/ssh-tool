package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// sudoHost is a server whose sudo takes password: it plays the part of
// internal/ssh/runsudo.go's script. Other commands print "plain", or fail when
// they ask whether sudo is free.
func sudoHost(t *testing.T, password string, tries *atomic.Int32) (int, gossh.PublicKey) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := gossh.NewSignerFromKey(priv)
	cfg := &gossh.ServerConfig{PasswordCallback: func(gossh.ConnMetadata, []byte) (*gossh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	asks := regexp.MustCompile(`-S -p (\S+)-ask -v`)
	run := func(ch gossh.Channel, cmd string) uint32 {
		if strings.Contains(cmd, "sudo -k -n true") || cmd == "sudo -k" {
			return 1
		}
		m := asks.FindStringSubmatch(cmd)
		if m == nil {
			_, _ = ch.Write([]byte("sudo: a terminal is required to read the password\n"))
			return 1
		}
		in := bufio.NewReader(ch)
		for {
			_, _ = ch.Stderr().Write([]byte(m[1] + "-ask"))
			l, err := in.ReadString('\n')
			if err != nil {
				_, _ = ch.Stderr().Write([]byte(m[1] + "-no\n"))
				return 1
			}
			tries.Add(1)
			if strings.TrimSpace(l) == password {
				_, _ = ch.Stderr().Write([]byte(m[1] + "-in\n"))
				if cmd, _ := io.ReadAll(in); string(cmd) != "sudo id"+m[1]+"-end" {
					return 1
				}
				_, _ = ch.Write([]byte("as root\n"))
				return 0
			}
		}
	}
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
							go func() {
								st := run(ch, p.Cmd)
								_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ S uint32 }{st}))
								ch.Close()
							}()
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, signer.PublicKey()
}

func TestMcpRunSudo(t *testing.T) {
	var tries atomic.Int32
	a := newDbTestApp(t)
	a.sessionMeta = map[string]sessionMetaEntry{}
	a.pool = sshlayer.NewPool()
	a.connectCancels = map[string]*connectCancel{}
	a.forwards = sshlayer.NewForwardPool()
	a.mcp, a.ctx = newMcpState(), context.Background()
	p, key := sudoHost(t, "dummy-A", &tries)
	if err := a.db.UpsertKnownHost("127.0.0.1", p, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()), gossh.FingerprintSHA256(key)); err != nil {
		t.Fatal(err)
	}
	port, user, on, off := uint16(p), "ops", true, false
	c, err := a.db.CreateConnection(store.NewConnection{Name: "web", Hostname: "127.0.0.1", Overrides: store.InheritableSettings{Port: &port, Username: &user}})
	if err != nil {
		t.Fatal(err)
	}
	set := func(v *bool) {
		t.Helper()
		if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &store.InheritableSettings{Port: &port, Username: &user, LlmSudo: v}}); err != nil {
			t.Fatal(err)
		}
	}
	password := func(pw string) {
		t.Helper()
		if err := a.SetConnectionPassword(c.ID, pw); err != nil {
			t.Fatal(err)
		}
	}
	password("dummy-A")
	res, err := a.sshConnectWith(context.Background(), c.ID, "", "", "", true, false, launchOpts{})
	if err != nil {
		t.Fatal(err)
	}
	sid := res.SessionID
	if sess, ok := a.pool.Get(sid); ok {
		sess.SetOnClose(func(string) {})
		defer sess.Disconnect()
	}
	// run answers at most one question with d and says whether there was one.
	run := func(cmd string, d mcpDecision) (out string, asked bool, err error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		done, answered := make(chan struct{}), make(chan bool, 1)
		go func() {
			for {
				select {
				case <-done:
					answered <- false
					return
				case <-time.After(2 * time.Millisecond):
				}
				a.mcp.approvalsMu.Lock()
				for _, ch := range a.mcp.approvals {
					ch <- d
					a.mcp.approvalsMu.Unlock()
					answered <- true
					return
				}
				a.mcp.approvalsMu.Unlock()
			}
		}()
		out, err = a.mcpRun(ctx, sid, cmd, "why")
		close(done)
		return out, <-answered, err
	}
	want := func(name string, wantAsked bool, wantOut string, wantTries int32, out string, asked bool, err error) {
		t.Helper()
		got := out
		if err != nil {
			got += " " + err.Error()
		}
		if asked != wantAsked || !strings.Contains(got, wantOut) || tries.Load() != wantTries {
			t.Errorf("%s: asked %v, %q, %d passwords given; want %v, %q, %d", name, asked, got, tries.Load(), wantAsked, wantOut, wantTries)
		}
		if strings.Contains(got, "dummy") {
			t.Errorf("%s: the password is in the result", name)
		}
	}
	share := func(level string) {
		t.Helper()
		if err := a.McpShareSession(sid, level, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Off: as ever, with a word on what can be done.
	share("read-run-yolo")
	out, asked, err := run("sudo id", mcpDecisionRun)
	want("off", false, "LLM may use sudo", 0, out, asked, err)

	set(&on)
	out, asked, err = run("sudo id", mcpDecisionDeny)
	want("denied", true, "denied", 0, out, asked, err)
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("yolo asks", true, "as root", 1, out, asked, err)
	out, asked, err = run("sudo id", mcpDecisionRunSession)
	want("yolo asks again", true, "as root", 2, out, asked, err)
	out, asked, err = run("sudo id", mcpDecisionDeny)
	want("remembered", false, "as root", 3, out, asked, err)
	out, asked, err = run("sudo rm -rf /", mcpDecisionDeny)
	want("catastrophic all the same", true, "denied", 3, out, asked, err)
	out, asked, err = run("id -un > /tmp/x", mcpDecisionDeny)
	want("no sudo, no password", false, "", 3, out, asked, err)
	out, asked, err = run("./deploy.sh", mcpDecisionDeny)
	want("sudo in a script", false, "sudo sh -c", 3, out, asked, err)

	// Elsewhere every command is asked about, remembered or not, and the
	// answer for a session is not one of them.
	share("read-run")
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("read-run", true, "as root", 4, out, asked, err)
	out, asked, err = run("sudo id", mcpDecisionRunSession)
	want("not offered", true, "denied", 4, out, asked, err)

	// Auto-run given again asks again.
	share("read-run-yolo")
	out, asked, err = run("sudo id", mcpDecisionRunSession)
	want("auto-run again", true, "as root", 5, out, asked, err)

	// Switched off, it is off at once.
	set(&off)
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("off again", false, "LLM may use sudo", 5, out, asked, err)
	set(&on)

	// A refused password is tried once, and forgotten.
	password("dummy-B")
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("refused", false, "it refused the saved password", 6, out, asked, err)
	password("dummy-A")
	out, asked, err = run("sudo id", mcpDecisionRunSession)
	want("asks after a refusal", true, "as root", 7, out, asked, err)

	// Taken back while the server or a password manager was waited for.
	if err := a.sudoStillAllowed(sid, false); err != nil {
		t.Error(err)
	}
	share("read-run")
	a.rememberSudo(sid, a.shareNo(sid)) // ticked after auto-run went
	if a.sudoRemembered(sid) || a.sudoStillAllowed(sid, false) == nil || a.sudoStillAllowed(sid, true) != nil {
		t.Error("auto-run taken back does not count")
	}
	set(&off)
	if a.sudoStillAllowed(sid, true) == nil {
		t.Error("the switch does not count")
	}
	set(&on)
	share("read-run-yolo")

	// Another user than the saved password's.
	a.metaMu.Lock()
	meta := a.sessionMeta[sid]
	other := meta
	other.endpoint = strings.Replace(meta.endpoint, "ops@", "bob@", 1)
	a.sessionMeta[sid] = other
	a.metaMu.Unlock()
	if a.savesSudoPassword(sid) || a.resolveSudoCandidate(sid) != "" {
		t.Error("the password goes to another user's sudo")
	}
	a.metaMu.Lock()
	a.sessionMeta[sid] = meta
	a.metaMu.Unlock()

	// Ticked after the switch went off.
	set(&off)
	a.rememberSudo(sid, a.shareNo(sid))
	if a.sudoRemembered(sid) {
		t.Error("remembered with the switch off")
	}
	set(&on)

	// Ticked for a share that has ended since.
	was := a.shareNo(sid)
	if err := a.McpUnshareSession(sid); err != nil {
		t.Fatal(err)
	}
	share("read-run-yolo")
	if a.rememberSudo(sid, was); a.sudoRemembered(sid) {
		t.Error("remembered for another share")
	}

	// Off and on again is a new start.
	set(&off)
	a.mcpSweepGrants()
	set(&on)
	out, asked, err = run("sudo id", mcpDecisionRunSession)
	want("switched off meanwhile", true, "as root", 8, out, asked, err)

	// A saved one that cannot be read stops the command.
	_ = a.vault.Lock(false)
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("vault locked", false, "could not be read", 8, out, asked, err)
	if err := a.vault.Unlock("lab passphrase", false); err != nil {
		t.Fatal(err)
	}

	// Without a password sudo decides.
	if err := a.ClearConnectionPassword(c.ID); err != nil {
		t.Fatal(err)
	}
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("none saved", false, "none saved", 8, out, asked, err)
	password("dummy-A")

	// It goes with the share.
	if err := a.McpUnshareSession(sid); err != nil {
		t.Fatal(err)
	}
	share("read-run-yolo")
	out, asked, err = run("sudo id", mcpDecisionDeny)
	want("shared anew", true, "denied", 8, out, asked, err)

	// The connection leads elsewhere by now: its password stays here.
	b := "b.example.com"
	if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Hostname: &b}); err != nil {
		t.Fatal(err)
	}
	out, asked, err = run("sudo id", mcpDecisionRun)
	want("edited", false, "", 8, out, asked, err)

	n := 0
	for _, e := range a.McpActivityList(sid) {
		if e.SudoPassword {
			n++
		}
	}
	if n != 8 {
		t.Errorf("%d entries say the password was used", n)
	}
}
