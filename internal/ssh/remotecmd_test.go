package ssh

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestShellCommand(t *testing.T) {
	if c, err := ShellCommand("", "", "", ""); c != "" || err != nil {
		t.Fatalf("plain: %q %v", c, err)
	}
	c, err := ShellCommand("abcd1234-build", "", "", "")
	if err != nil || !strings.HasPrefix(c, "exec sh -c '") || !strings.Contains(c, "new-session -A -D -s abcd1234-build") {
		t.Fatalf("tmux: %q %v", c, err)
	}
	c, _ = ShellCommand("", "app", "sudo", "")
	if !strings.HasPrefix(c, `exec sudo -p '[sudo] password for %p (ssh-tool): ' -iu app sh -c '`) ||
		!strings.Contains(c, becomeOkMarkPrintf) || !strings.Contains(c, `exec "${SHELL:-/bin/sh}" -l`) {
		t.Fatalf("sudo: %q", c)
	}
	c, _ = ShellCommand("", "app", "su", "")
	// env, not an assignment prefix: csh login shells cannot parse that.
	if !strings.HasPrefix(c, "exec env LC_ALL=C su - app -c ") || !strings.Contains(c, becomeOkMarkPrintf) {
		t.Fatalf("su: %q", c)
	}
	c, _ = ShellCommand("x-y", "app", "su", "")
	if !strings.HasPrefix(c, "exec env LC_ALL=C su - app -c ") || !strings.Contains(c, "new-session -A -D -s x-y") {
		t.Fatalf("su + tmux: %q", c)
	}
	for _, bad := range [][3]string{{"a b", "", ""}, {"a;b", "", ""}, {"a.b", "", ""}, {"", "-u", "sudo"}, {"", "a b", "sudo"}, {"", "$(id)", "su"}, {"", "a'b", "sudo"}} {
		if _, err := ShellCommand(bad[0], bad[1], bad[2], ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, ok := range []string{"app", "svc-app.1", "user@example.com", `EXAMPLE\user`, "machine$"} {
		if err := ValidBecomeUser(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}

func TestShellCommandStartDir(t *testing.T) {
	c, _ := ShellCommand("", "", "", "~/logs/app 1")
	if c != "exec sh -c "+shellQuote(`cd -- "$HOME"/'logs/app 1' 2>/dev/null || { printf 'ssh-tool: cannot open the start directory\r\n'; cd; }; exec "${SHELL:-/bin/sh}" -l`) {
		t.Fatalf("plain + dir: %q", c)
	}
	c, _ = ShellCommand("ab-x", "", "", "/var/log/nginx")
	if !strings.Contains(c, "d=/var/log/nginx;") || !strings.Contains(c, `new-session -A -D -s ab-x -c "$d"`) {
		t.Fatalf("tmux + dir: %q", c)
	}
	c, _ = ShellCommand("", "app", "sudo", "/srv/app")
	if !strings.Contains(c, "cd -- /srv/app") || !strings.Contains(c, becomeOkMarkPrintf) {
		t.Fatalf("become + dir: %q", c)
	}
	if _, err := ShellCommand("", "", "", "a\nb"); err == nil {
		t.Fatal("two-line start directory accepted")
	}
}

func TestTmuxSessionName(t *testing.T) {
	n, err := TmuxSessionName("0f1e2d3c-aaaa-bbbb", "build")
	if err != nil || n != "0f1e2d3c-build" {
		t.Fatalf("%q %v", n, err)
	}
	if _, err := TmuxSessionName("0f1e2d3c", "a.b"); err == nil {
		t.Fatal("dotted name accepted")
	}
}

func TestParseTmuxLs(t *testing.T) {
	got := parseTmuxLs("a-x 1 1700000000\nb-y 0 1700000001\n\ngarbage\n")
	if len(got) != 2 || !got[0].Attached || got[1].Attached || got[1].Activity != 1700000001 {
		t.Fatalf("%+v", got)
	}
}

type fakeShell struct {
	mu     sync.Mutex
	in     bytes.Buffer
	ready  chan struct{}
	failed chan string
}

func newFakeShell() *fakeShell {
	return &fakeShell{ready: make(chan struct{}, 1), failed: make(chan string, 1)}
}

func (f *fakeShell) watcher(method string, pw *string) *shellWatcher {
	return newShellWatcher(true, method, pw,
		func(b []byte) error { f.mu.Lock(); f.in.Write(b); f.mu.Unlock(); return nil },
		func() { f.ready <- struct{}{} },
		func(r string) { f.failed <- r })
}

func (f *fakeShell) typed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.in.String()
}

func shortTimers(t *testing.T) {
	a := becomeAfterUp
	becomeAfterUp = 20 * time.Millisecond
	t.Cleanup(func() { becomeAfterUp = a })
}

func waitReady(t *testing.T, f *fakeShell) {
	t.Helper()
	select {
	case <-f.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("initial command never released")
	}
}

func notReady(t *testing.T, f *fakeShell) {
	t.Helper()
	select {
	case <-f.ready:
		t.Fatal("released before the switch was confirmed")
	case <-time.After(150 * time.Millisecond):
	}
}

const ok = becomeOkMark

func TestWatcherTypesSudoPassword(t *testing.T) {
	shortTimers(t)
	f := newFakeShell()
	pw := "s3cret"
	w := f.watcher("sudo", &pw)
	w.Write([]byte("We trust you have received the usual lecture...\r\n"))
	notReady(t, f) // silence after a lecture proves nothing (slow PAM)
	w.Write([]byte("[sudo] password for tester (ssh-tool): "))
	if f.typed() != "s3cret\n" {
		t.Fatalf("typed %q", f.typed())
	}
	w.Write([]byte("\r\n"))
	notReady(t, f)
	w.Write([]byte(ok + "app@host:~$ "))
	waitReady(t, f)
}

func TestWatcherStopsOnWrongPassword(t *testing.T) {
	shortTimers(t)
	f := newFakeShell()
	pw := "wrong"
	w := f.watcher("sudo", &pw)
	w.Write([]byte("[sudo] password for tester (ssh-tool): "))
	// The failure split across two writes must still be seen.
	w.Write([]byte("\r\nSorry,"))
	w.Write([]byte(" try again.\r\n[sudo] password for tester (ssh-tool): "))
	if f.typed() != "wrong\n\x03" {
		t.Fatalf("typed %q: the password must go once, then Ctrl-C", f.typed())
	}
	select {
	case r := <-f.failed:
		if !strings.Contains(r, "refused") {
			t.Fatalf("reason %q", r)
		}
	case <-time.After(time.Second):
		t.Fatal("no failure reported")
	}
	notReady(t, f)
}

func TestWatcherSuAndManual(t *testing.T) {
	shortTimers(t)
	f := newFakeShell()
	pw := "app123"
	w := f.watcher("su", &pw)
	w.Write([]byte("Password: "))
	w.Write([]byte("\r\n" + ok + "app@host:~$ "))
	waitReady(t, f)
	if f.typed() != "app123\n" {
		t.Fatalf("su typed %q", f.typed())
	}

	// No password known: nothing typed, the lines wait for the user's answer.
	m := newFakeShell()
	w = m.watcher("sudo", nil)
	w.Write([]byte("[sudo] password for tester (ssh-tool): "))
	notReady(t, m)
	w.Write([]byte("\r\n" + ok))
	waitReady(t, m)
	if m.typed() != "" {
		t.Fatalf("typed %q", m.typed())
	}
}

func TestWatcherNoPrompt(t *testing.T) {
	shortTimers(t)
	f := newFakeShell()
	pw := "x"
	w := f.watcher("sudo", &pw)
	w.Write([]byte(ok + "app@host:~$ ")) // NOPASSWD: straight to the shell
	waitReady(t, f)
	if f.typed() != "" {
		t.Fatalf("typed %q", f.typed())
	}
	g := newFakeShell()
	g.watcher("sudo", &pw) // no output at all: nothing is sent
	notReady(t, g)
}

func TestWatcherMarkAfterLongChunk(t *testing.T) {
	w := newShellWatcher(false, "", nil, nil, nil, nil)
	w.Write([]byte(newSessionMark + strings.Repeat("x", 600)))
	if !w.Fresh() {
		t.Fatal("a mark followed by a long banner in the same chunk was lost")
	}
}

func TestWatcherFresh(t *testing.T) {
	got := make(chan struct{}, 1)
	w := newShellWatcher(false, "", nil, nil, nil, nil)
	w.onFresh = func() { got <- struct{}{} }
	w.Write([]byte("\x1b]7701;ssh-tool-ne"))
	w.Write([]byte("w-session\x07\x1b[H\x1b[2J"))
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("mark not seen across two chunks")
	}
	if !w.Fresh() {
		t.Fatal("Fresh false")
	}
	if !strings.Contains(tmuxAttachScript("ab-x", ""), `printf '\033]7701;ssh-tool-new-session\007'`) {
		t.Fatal("script does not print the mark the watcher looks for")
	}
}

func TestWatcherDetach(t *testing.T) {
	w := newShellWatcher(false, "", nil, nil, nil, nil)
	w.Write([]byte("\x1b[?1049l[detached (from sess"))
	w.Write([]byte("ion abcd-build)]\r\n"))
	if !w.Detached() {
		t.Fatal("detach not seen across two chunks")
	}
}

// Against a real sshd with tmux, sudo and a suid su. Users tester/s3cret
// (sudoer, asked for its password) and app/app123:
//
//	printf '%s\n' 'FROM alpine:3.20' \
//	  'RUN apk add --no-cache openssh tmux sudo bash shadow util-linux-login && ssh-keygen -A \' \
//	  ' && adduser -D -s /bin/bash tester && echo tester:s3cret | chpasswd \' \
//	  ' && adduser -D -s /bin/bash app && echo app:app123 | chpasswd \' \
//	  ' && echo "tester ALL=(ALL) ALL" > /etc/sudoers.d/tester \' \
//	  ' && sed -i "s/^#\?PasswordAuthentication.*/PasswordAuthentication yes/" /etc/ssh/sshd_config' \
//	  'CMD ["/usr/sbin/sshd","-D","-e"]' | docker build -t ssh-tool-tmuxlab -
//	docker run -d --rm --name tmuxlab -p 127.0.0.1:2298:22 ssh-tool-tmuxlab
//	SSHTEST_TMUXLAB=127.0.0.1:2298 go test ./internal/ssh/ -run TestTmuxLab
func TestTmuxLab(t *testing.T) {
	addr := os.Getenv("SSHTEST_TMUXLAB")
	if addr == "" {
		t.Skip("SSHTEST_TMUXLAB not set")
	}
	dial := func() *ssh.Client {
		c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "tester",
			Auth: []ssh.AuthMethod{ssh.Password("s3cret")}, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	type run struct {
		out    *bytes.Buffer
		mu     *sync.Mutex
		done   chan error
		w      *shellWatcher
		failed chan string
	}
	start := func(c *ssh.Client, tmux, become, method string, pw *string, line string) run {
		s, err := c.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		_ = s.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{ssh.ECHO: 1})
		in, _ := s.StdinPipe()
		r := run{out: &bytes.Buffer{}, mu: &sync.Mutex{}, done: make(chan error, 1), failed: make(chan string, 1)}
		send := func() { in.Write([]byte(line + "\n")) }
		r.w = newShellWatcher(become != "", method, pw,
			func(b []byte) error { _, err := in.Write(b); return err },
			func() { go send() }, func(x string) { r.failed <- x })
		pr, pw2 := ioPipe()
		s.Stdout = pw2
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := pr.Read(buf)
				if n > 0 {
					r.w.Write(buf[:n])
					r.mu.Lock()
					r.out.Write(buf[:n])
					r.mu.Unlock()
				}
				if err != nil {
					return
				}
			}
		}()
		cmd, err := ShellCommand(tmux, become, method, "")
		if err != nil {
			t.Fatal(err)
		}
		if cmd == "" {
			err = s.Shell()
		} else {
			err = s.Start(cmd)
		}
		if err != nil {
			t.Fatal(err)
		}
		if become == "" {
			// Wait for the far side: a plain shell or tmux is up once it has
			// drawn something (an attach redraws; a new session marks fresh).
			go func() {
				deadline := time.Now().Add(10 * time.Second)
				for time.Now().Before(deadline) {
					r.mu.Lock()
					n := r.out.Len()
					r.mu.Unlock()
					if n > 0 {
						time.Sleep(300 * time.Millisecond)
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				send()
			}()
		}
		go func() { r.done <- s.Wait() }()
		return r
	}
	waitFor := func(r run, want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			r.mu.Lock()
			ok := strings.Contains(r.out.String(), want)
			r.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		t.Fatalf("no %q in %q", want, r.out.String())
	}
	pw := "s3cret"
	apw := "app123"
	bad := "nope"
	name := "labtest-" + strings.ReplaceAll(t.Name(), "/", "")
	// Leftovers of a run cut short would make rename / create collide.
	for _, n := range []string{name, name + "-r", name + "-fresh", name + "-su", name + "-sudo"} {
		_ = KillTmuxSession(dial(), n, "", "", nil)
	}

	t.Run("sudo", func(t *testing.T) {
		r := start(dial(), "", "app", "sudo", &pw, "id -un; echo LAB-$((40+2))")
		waitFor(r, "app\r\nLAB-42\r\n") // id's output, then the echo's

	})
	t.Run("su_tmux", func(t *testing.T) {
		r := start(dial(), name+"-su", "app", "su", &apw, "id -un; echo LAB-$((40+2))")
		waitFor(r, "LAB-42")
		r.mu.Lock()
		alt := strings.Contains(r.out.String(), "\x1b[?1049h")
		r.mu.Unlock()
		if alt {
			t.Error("tmux switched to the alternate screen")
		}
		c := dial()
		list, err := ListTmuxSessions(c, "app", "su")
		if err != ErrBecomeNeedsPassword {
			t.Errorf("su listing: %v %v", list, err)
		}
		t0 := time.Now()
		if err := KillTmuxSession(c, name+"-su", "app", "su", nil); err == nil || !strings.Contains(err.Error(), "none is set") || time.Since(t0) > 10*time.Second {
			t.Fatalf("su without a password must stop at once with a reason: %v after %s", err, time.Since(t0))
		}
		if err := KillTmuxSession(c, name+"-su", "app", "su", &apw); err != nil {
			t.Fatalf("kill as app: %v", err)
		}
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
			t.Fatal("the attached client did not end after kill")
		}
	})
	t.Run("sudo_tmux", func(t *testing.T) {
		r := start(dial(), name+"-sudo", "app", "sudo", &pw, "id -un; echo LAB-$((40+2))")
		waitFor(r, "LAB-42")
		c := dial()
		if _, err := ListTmuxSessions(c, "app", "sudo"); err != ErrBecomeNeedsPassword {
			t.Errorf("sudo -n listing with a password-asking sudo: %v", err)
		}
		if err := KillTmuxSession(c, name+"-sudo", "app", "sudo", &pw); err != nil {
			t.Fatalf("kill via sudo: %v", err)
		}
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
			t.Fatal("the attached client did not end after kill")
		}
		bad := "nope"
		if err := KillTmuxSession(c, name+"-sudo", "app", "sudo", &bad); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("kill with a wrong password: %v", err)
		}
	})
	t.Run("sudo_wrong_password", func(t *testing.T) {
		r := start(dial(), "", "app", "sudo", &bad, "echo NEVER")
		select {
		case f := <-r.failed:
			if !strings.Contains(f, "refused") {
				t.Fatal(f)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("no failure")
		}
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
			t.Fatal("sudo did not exit after Ctrl-C")
		}
		r.mu.Lock()
		never := strings.Contains(r.out.String(), "NEVER")
		r.mu.Unlock()
		if never {
			t.Fatal("initial command sent after a refused password")
		}
	})
	t.Run("tmux_fresh_mark", func(t *testing.T) {
		n := name + "-fresh"
		a := start(dial(), n, "", "", nil, "echo ONE-$((1+1))")
		waitFor(a, "ONE-2\r\n")
		if !a.w.Fresh() {
			t.Fatal("a new session was not marked fresh")
		}
		b := start(dial(), n, "", "", nil, "echo TWO")
		waitFor(b, "ONE-2") // attached: history, no mark
		if b.w.Fresh() {
			t.Fatal("an attached session was marked fresh")
		}
		_ = KillTmuxSession(dial(), n, "", "", nil)
	})
	t.Run("tmux_takeover", func(t *testing.T) {
		a := start(dial(), name, "", "", nil, "echo FIRST-$((6*7))")
		waitFor(a, "FIRST-42\r\n")
		list, err := ListTmuxSessions(dial(), "", "")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, s := range list {
			found = found || (s.Name == name && s.Attached)
		}
		if !found {
			t.Fatalf("%s not listed as attached: %+v", name, list)
		}
		b := start(dial(), name, "", "", nil, "echo SECOND-CLIENT")
		waitFor(b, "FIRST-42") // history is there
		select {
		case err := <-a.done:
			if err != nil {
				t.Fatalf("first client exit: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("first client not detached")
		}
		if !a.w.Detached() {
			t.Fatal("detach line not seen")
		}
		renamed := name + "-r"
		if err := RenameTmuxSession(dial(), name, renamed, "", "", nil); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if err := RenameTmuxSession(dial(), name, renamed, "", "", nil); err != ErrNoTmuxSession {
			t.Fatalf("rename of a gone session: %v", err)
		}
		if err := KillTmuxSession(dial(), renamed, "", "", nil); err != nil {
			t.Fatal(err)
		}
	})
}

func ioPipe() (*io.PipeReader, *io.PipeWriter) { return io.Pipe() }
