//go:build !windows

package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// execServer is an SSH server that runs each command in a local sh, with dir
// first on the PATH (a stand-in sudo).
func execServer(t *testing.T, dir string) *ssh.Client {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_, chans, reqs, err := ssh.NewServerConn(c, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			ch, creqs, err := nc.Accept()
			if err != nil {
				return
			}
			go func() {
				pid := 0
				defer func() { // the channel is closed
					if pid != 0 {
						_ = syscall.Kill(-pid, syscall.SIGKILL)
					}
				}()
				for rq := range creqs {
					if rq.Type != "exec" {
						_ = rq.Reply(false, nil)
						continue
					}
					var p struct{ Cmd string }
					_ = ssh.Unmarshal(rq.Payload, &p)
					_ = rq.Reply(true, nil)
					cmd := exec.Command("sh", "-c", p.Cmd)
					cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
					cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
					in, _ := cmd.StdinPipe()
					cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
					if err := cmd.Start(); err != nil {
						ch.Close()
						continue
					}
					pid = cmd.Process.Pid
					go func() {
						buf := make([]byte, 1024)
						for {
							n, err := ch.Read(buf)
							if n > 0 {
								_, _ = in.Write(buf[:n])
							}
							if err != nil {
								break
							}
						}
						_ = in.Close()
					}()
					go func() {
						_ = cmd.Wait()
						code := cmd.ProcessState.ExitCode()
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{uint32(code)}))
						ch.Close()
					}()
				}
			}()
		}
	}()
	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{User: "u", HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

// fakeSudo asks up to three times for "right" and then runs the command with
// the file made readable.
const fakeSudo = `#!/bin/sh
echo asked >> "$(dirname "$0")/sudo.log"
[ "$1" = -S ] || exit 9
prompt=$3; shift 3
for i in 1 2 3; do
  printf '%s' "$prompt" >&2
  read -r pw || exit 1
  if [ "$pw" = right ]; then printf '\nlog\n\nSorry, try again.\n' >&2; exec cat "$(dirname "$0")/secret"; fi
  printf '\nSorry, try again.\n' >&2
done
echo 'sudo: 3 incorrect password attempts' >&2
exit 1
`

func waitTail(t *testing.T, h *LogTailHandle, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	ev, msg := h.State()
	lines, _ := h.Snapshot()
	t.Fatalf("%s: never happened; state %q %q, lines %v", what, ev, msg, lines)
}

func inState(h *LogTailHandle, want, msg string) func() bool {
	return func() bool {
		ev, m := h.State()
		return ev == want && strings.Contains(m, msg)
	}
}

func TestLogTailReadsWithoutSudo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o755); err != nil {
		t.Fatal(err)
	}
	client := execServer(t, dir)
	log := filepath.Join(dir, "app's.log")
	var want strings.Builder
	for i := 1; i <= 4500; i++ {
		fmt.Fprintf(&want, "line %d\n", i)
	}
	if err := os.WriteFile(log, []byte(want.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := StartLogTail(client, false, false, LogTailOptions{Kind: LogTailFile, Path: log, Lines: 4000}, nil, func(string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "all seed lines", func() bool { _, n := h.Snapshot(); return n == 4000 })
	if l, _ := h.Since(3998); len(l) != 2 || l[1].Text != "line 4500" || l[0].Seq != 3999 {
		t.Errorf("since: %v", l)
	}
	if l, _ := h.Since(4000); l != nil {
		t.Errorf("since the end: %v", l)
	}
	if _, err := os.Stat(filepath.Join(dir, "sudo.log")); err == nil {
		t.Error("sudo was used for a readable file")
	}
	h.Stop()
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		t.Error("stop did not end the tail")
	}

	// A file that is not there yet is waited for, without sudo.
	later := filepath.Join(dir, "later.log")
	h2, _ := StartLogTail(client, false, false, LogTailOptions{Kind: LogTailFile, Path: later}, nil, func(string, string) {})
	defer h2.Stop()
	waitTail(t, h2, "tail's note about the missing file", func() bool { _, n := h2.Snapshot(); return n > 0 })
	if err := os.WriteFile(later, []byte("here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitTail(t, h2, "the file's line", func() bool {
		l, _ := h2.Snapshot()
		return l[len(l)-1].Text == "here"
	})
}

func TestLogTailSudoPassword(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"sudo": fakeSudo, "secret": "from root\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	locked := filepath.Join(dir, "locked.log")
	if err := os.WriteFile(locked, []byte("x\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	client := execServer(t, dir)
	start := func(saved func() string) *LogTailHandle {
		h, err := StartLogTail(client, false, false, LogTailOptions{Kind: LogTailFile, Path: locked}, saved, func(string, string) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Stop)
		return h
	}
	rootLine := func(h *LogTailHandle) func() bool {
		return func() bool {
			l, _ := h.Snapshot()
			return slices.ContainsFunc(l, func(l LogTailLine) bool { return l.Text == "from root" })
		}
	}

	h := start(nil)
	waitTail(t, h, "the question", inState(h, "needs_password", ""))
	h.ProvidePassword("wrong")
	waitTail(t, h, "the refusal", inState(h, "needs_password", "did not accept"))
	h.ProvidePassword("right")
	waitTail(t, h, "the log", rootLine(h))
	// It drops at once; the reconnect does not ask again.
	waitTail(t, h, "the second run", func() bool { _, n := h.Snapshot(); return n >= 8 })
	// The log's own blank line and words are kept, sudo's are not.
	var text []string
	l, _ := h.Snapshot()
	for _, x := range l[:4] {
		text = append(text, x.Text)
	}
	slices.Sort(text)
	if !slices.Equal(text, []string{"", "Sorry, try again.", "from root", "log"}) {
		t.Errorf("lines %q", text)
	}
	h.Stop()

	h = start(func() string { return "right" })
	waitTail(t, h, "the log with the saved password", rootLine(h))
	h.Stop()

	h = start(func() string { return "old" })
	waitTail(t, h, "a question after the saved one is refused", inState(h, "needs_password", "did not accept"))
	h.ProvidePassword("bad")
	time.Sleep(200 * time.Millisecond)
	waitTail(t, h, "a third question", inState(h, "needs_password", ""))
	h.ProvidePassword("bad")
	waitTail(t, h, "the end", inState(h, "failed", "3 incorrect password attempts"))
	<-h.Done()
}

// Stop ends a tail whose first check hangs on the server.
func TestLogTailStopDuringProbe(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\ntouch \"$0.on\"\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := StartLogTail(execServer(t, dir), false, false, LogTailOptions{Kind: LogTailContainer, Container: "x"}, nil, func(string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "the check", func() bool { _, err := os.Stat(filepath.Join(dir, "docker.on")); return err == nil })
	h.Stop()
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		t.Error("still running")
	}
}

// A sudo that asks nothing may still not allow tail: the login user then waits
// for the file, as it would without sudo.
func TestLogTailMissingFileWithoutSudoRight(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o755); err != nil { // refuses -n
		t.Fatal(err)
	}
	later := filepath.Join(dir, "later.log")
	h, err := StartLogTail(execServer(t, dir), false, true, LogTailOptions{Kind: LogTailFile, Path: later}, nil, func(string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Stop()
	waitTail(t, h, "tail's note", func() bool { _, n := h.Snapshot(); return n > 0 })
	if err := os.WriteFile(later, []byte("here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "the line", func() bool { l, _ := h.Snapshot(); return l[len(l)-1].Text == "here" })
	if _, err := os.Stat(filepath.Join(dir, "sudo.log")); err != nil {
		t.Error("sudo was not tried first")
	}
}
