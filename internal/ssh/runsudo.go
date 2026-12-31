package ssh

// A command with sudo in it, on a login whose sudo asks for a password.
//
// The password goes to one program only: a "sudo -v" the app starts itself,
// before anything of the command runs. sudo then remembers the login for the
// process that started it, and that process turns into the shell that runs the
// command (exec keeps its pid), so sudo called from the command asks nothing.
// The command never has the password: it is not in its text, its environment
// or its input. What this cannot help is a login whose own start files catch
// it, which run before anything of ours.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

// ErrSudoRefused: sudo did not let the login in. The command did not run.
var ErrSudoRefused = errors.New("sudo did not let the login in; the command was not run")

// sudoAuthTimeout bounds the wait for sudo to let the login in: a PAM setup
// that asks for something else as well (a code) gets no answer.
var sudoAuthTimeout = 45 * time.Second

// sudoElsewhere are commands after which "sudo" is no sudo of this login: it
// runs in a container or on another host, or is only text.
var sudoElsewhere = map[string]bool{
	"docker": true, "podman": true, "nerdctl": true, "docker-compose": true, "kubectl": true, "oc": true, "crictl": true,
	"lxc": true, "incus": true, "ssh": true, "echo": true, "printf": true, "grep": true, "which": true, "man": true,
}

// sudoWrappers come before the command itself.
var sudoWrappers = map[string]bool{"env": true, "nice": true, "nohup": true, "time": true, "exec": true, "command": true, "then": true, "do": true, "else": true, "if": true, "!": true, "{": true}

// UsesSudo reports whether the command calls sudo, as far as its words tell.
// A false hit costs a question and a login at sudo.
func UsesSudo(command string) bool {
	for _, text := range dangerText(command) {
		for _, seg := range splitSegments(text) {
			leads := true // no command name yet
			for _, tok := range strings.Fields(seg) {
				name := path.Base(dangerToken(tok))
				if name == "sudo" {
					return true
				}
				if leads && sudoElsewhere[name] && !isEnvAssignment(tok) {
					break
				}
				leads = leads && (isEnvAssignment(tok) || sudoWrappers[name])
			}
		}
	}
	return false
}

// SudoAsks reports whether sudo wants a password from this login: false for
// root, for a login that may sudo without one, and without a sudo. A login that
// sudo still remembers (-k) does not count: some servers share it between
// sessions, and an earlier command may have opened it.
func SudoAsks(ctx context.Context, client *ssh.Client) (bool, error) {
	sess, err := openSession(ctx, client)
	if err != nil {
		return false, err
	}
	defer sess.Close()
	err = runSession(ctx, sess, `/bin/sh -c '[ "$(id -u)" = 0 ] || sudo -k -n true'`)
	if exit := (*ssh.ExitError)(nil); errors.As(err, &exit) {
		return exit.ExitStatus() != 127, nil
	}
	return false, err
}

// SudoNoTicket reports whether out says that sudo wanted a password and had
// nowhere to ask for it.
func SudoNoTicket(out string) bool {
	for _, s := range []string{
		"sudo: a terminal is required", "sudo: a password is required", // 1.9
		"sudo: no tty present",              // 1.8
		"incorrect authentication attempts", // sudo-rs
	} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
}

// sudoScript is the command line for the server. It has no single quote, double
// backslash or ! in it, so that any login shell hands it to sh as it is. The
// command comes as input once sudo is open: no quoting, and no other limit on
// its length than the server's own. It ends with a mark: a connection that breaks
// on the way ends the input too, and half a command must not run.
//
// sudo and sh are the system's own, not what PATH says. A shell that runs a
// lone "sudo x" by turning into it would leave sudo with another parent than
// the one it knows; with a line to follow, no shell does.
func sudoScript(nonce string) string {
	return `exec /bin/sh -c '` +
		`for s in /usr/bin/sudo /bin/sudo /usr/local/bin/sudo /run/wrappers/bin/sudo /usr/pkg/bin/sudo; do [ -x "$s" ] && break; s=; done; ` +
		`[ -n "$s" ] || { echo ` + nonce + `-none >&2; exit 1; }; ` +
		`"$s" -S -p ` + nonce + `-ask -v || { echo ` + nonce + `-no >&2; exit 1; }; ` +
		`echo ` + nonce + `-in >&2; ` +
		`c=$(cat); case "$c" in *` + nonce + `-end) c=${c%` + nonce + `-end};; *) echo "ssh-tool: the command did not arrive whole and was not run" >&2; exit 1;; esac; ` +
		`case "${SHELL##*/}" in ` +
		`sh|ash|dash|bash|zsh|ksh|ksh93|mksh|lksh|yash) exec "$SHELL" -c "eval \"\$1\"; exit \$?" sh "$c" </dev/null;; ` +
		`"") exec /bin/sh -c "eval \"\$1\"; exit \$?" sh "$c" </dev/null;; ` +
		// fish and csh, which both have $status.
		`*) n=$(printf "\nx"); exec "$SHELL" -c "$c${n%x}exit \$status" </dev/null;; esac'`
}

// sudoGate takes the command's stderr: until sudo let us in it answers the
// prompt, once, and keeps what sudo says; from then on it only passes on.
type sudoGate struct {
	nonce    string
	password string
	answer   func(line string) // sends it as input
	giveUp   func()            // ends the input
	out      *headWriter
	decided  chan struct{} // closed when sudo is done

	mu    sync.Mutex
	buf   []byte
	asked int
	state string // "", "in", "no", "none"
}

func (g *sudoGate) Write(p []byte) (int, error) {
	// Sent without the lock: a stalled connection must not hold result.
	if send := g.take(p); send != nil {
		send()
	}
	return len(p), nil
}

// take looks at p and returns what to send for it, if anything.
func (g *sudoGate) take(p []byte) func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state == "in" {
		_, _ = g.out.Write(p)
		return nil
	}
	if g.state != "" {
		return nil
	}
	g.buf = append(g.buf, p...)
	for _, s := range []string{"in", "no", "none"} {
		mark := []byte(g.nonce + "-" + s + "\n")
		i := bytes.Index(g.buf, mark)
		if i < 0 {
			continue
		}
		rest := g.buf[i+len(mark):]
		g.buf, g.state = g.buf[:i:i], s
		close(g.decided)
		if s == "in" {
			_, _ = g.out.Write(rest)
		}
		return nil
	}
	if n := bytes.Count(g.buf, []byte(g.nonce+"-ask")); n > g.asked {
		g.asked = n
		if n == 1 {
			return func() { g.answer(g.password + "\n") }
		}
		return g.giveUp // refused: once more would only count against the account
	}
	return nil
}

// result is how sudo ended, and what it said.
func (g *sudoGate) result() (state string, asked int, said string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var keep []string
	for line := range strings.Lines(string(g.buf)) {
		if line = strings.TrimSpace(line); line != "" && !strings.Contains(line, g.nonce) {
			keep = append(keep, line)
		}
	}
	return g.state, g.asked, strings.Join(keep, "\n")
}

// RunCaptureSudo is RunCapture for a command that calls sudo: password (the
// login's) opens sudo first. Nothing runs when sudo does not take it
// (ErrSudoRefused) or does not let the login in.
func RunCaptureSudo(ctx context.Context, client *ssh.Client, command, password string) (string, error) {
	if strings.ContainsAny(password, "\r\n\x00") || strings.Contains(command, "\x00") {
		return "", errors.New("the password or the command holds a character that cannot be sent")
	}
	sess, err := openSession(ctx, client)
	if err != nil {
		return "", err
	}
	defer sess.Close()
	done := usingSudo(client)
	defer done()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return "", err
	}
	var out headWriter
	g := &sudoGate{
		nonce: "sshtool-" + uuid.NewString(), password: password, out: &out, decided: make(chan struct{}),
		answer: func(line string) { _, _ = stdin.Write([]byte(line)) },
		giveUp: func() { _ = stdin.Close() },
	}
	sess.Stdout, sess.Stderr = &out, g
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	late := make(chan struct{})
	go func() {
		select {
		case <-g.decided:
			if state, _, _ := g.result(); state == "in" {
				_, _ = io.WriteString(stdin, command+g.nonce+"-end")
			}
			_ = stdin.Close()
		case <-runCtx.Done():
		case <-time.After(sudoAuthTimeout):
			close(late)
			cancel() // the server may hold the session for as long as sudo hangs
		}
	}()
	runErr := runSession(runCtx, sess, sudoScript(g.nonce))
	closeSharedSudo(ctx, client, done())
	state, asked, said := g.result()
	switch {
	case state == "in":
		return out.text(), runErr
	case ctx.Err() != nil:
		return "", runErr
	case state == "none":
		return "", errors.New("sudo is not installed on the host; the command was not run")
	case asked > 1:
		return "", fmt.Errorf("%w: it refused the saved password", ErrSudoRefused)
	}
	select {
	case <-late:
		return "", fmt.Errorf("%w: it asked for something the app cannot answer, or took too long%s", ErrSudoRefused, saidSuffix(said))
	default:
	}
	if state == "" && runErr != nil && said == "" {
		said = runErr.Error()
	}
	return "", fmt.Errorf("%w%s", ErrSudoRefused, saidSuffix(said))
}

// sudoUsers counts the commands with an open sudo per connection.
var sudoUsers = struct {
	sync.Mutex
	n map[*ssh.Client]int
}{n: map[*ssh.Client]int{}}

// usingSudo counts one in; done counts it out, once, and says whether it was
// the last.
func usingSudo(client *ssh.Client) (done func() bool) {
	sudoUsers.Lock()
	defer sudoUsers.Unlock()
	sudoUsers.n[client]++
	return sync.OnceValue(func() bool {
		sudoUsers.Lock()
		defer sudoUsers.Unlock()
		if sudoUsers.n[client]--; sudoUsers.n[client] > 0 {
			return false
		}
		delete(sudoUsers.n, client)
		return true
	})
}

// closeSharedSudo ends a sudo login that the server shares between sessions
// (timestamp_type=global): what is run later would find sudo open, asked about
// or not. Elsewhere this finds nothing to end. The last
// of the commands that run at once over the connection does it.
func closeSharedSudo(ctx context.Context, client *ssh.Client, last bool) {
	if !last {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	sess, err := openSession(ctx, client)
	if err != nil {
		return
	}
	defer sess.Close()
	_ = runSession(ctx, sess, "sudo -k")
}

func saidSuffix(said string) string {
	if said == "" {
		return ""
	}
	return ": " + said
}
