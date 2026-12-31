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
	"regexp"
	"slices"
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

// sudoWrappers come before the command itself and turn into it. Not timeout,
// xargs, find -exec or sh -c: they start sudo as a child of their own, for
// which the login the app opened does not count (see above).
var sudoWrappers = map[string]bool{"env": true, "nice": true, "ionice": true, "nohup": true, "stdbuf": true, "exec": true, "command": true, "time": true,
	"then": true, "do": true, "else": true, "if": true, "elif": true, "while": true, "until": true, "!": true, "{": true}

// UsesSudo reports whether the command calls this login's sudo, as far as its
// words tell: where a command name stands, not in an argument or a text.
func UsesSudo(command string) bool {
	for _, seg := range splitSegments(sudoSigns.Replace(shellCode(command))) {
		if segmentCallsSudo(strings.Fields(seg)) {
			return true
		}
	}
	return false
}

var sudoSigns = strings.NewReplacer("$(", ";", "(", ";", ")", ";", "`", ";", "&", ";")

func segmentCallsSudo(words []string) bool {
	prev := ""
	for _, tok := range words {
		name := path.Base(tok)
		switch {
		case name == "sudo" && !isEnvAssignment(tok):
			return true
		case prev == "command" && (tok == "-v" || tok == "-V"):
			return false
		case isEnvAssignment(tok) || sudoWrappers[name]:
		case prev != "" && (prev[0] == '-' || tok[0] == '-' || tok[0] >= '0' && tok[0] <= '9'):
			// An option, its value or a number belongs to what stands before it.
		default:
			return false
		}
		prev = name
	}
	return false
}

// Not <<< (a here-string) nor 1<<4.
var heredocStart = regexp.MustCompile(`(?:^|[^<])<<-?\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z_][\w.-]*))`)

// shellCode is command without what it only passes on: quoted text (but for
// the substitutions in double quotes), the lines of a heredoc and lines that
// are a comment. No shell parser, on purpose: a sudo it misses fails with a
// hint for the LLM, one it finds too many costs a question. Quotes that do not
// pair up (it's, in a comment at the end of a line) are left as they are.
func shellCode(command string) string {
	all := slices.Collect(strings.Lines(command))
	last := map[string]int{} // of each line, where it comes last
	for i, l := range all {
		last[strings.TrimSpace(l)] = i
	}
	var lines []string
	for i := 0; i < len(all); i++ {
		if strings.HasPrefix(strings.TrimSpace(all[i]), "#") {
			lines = append(lines, "\n")
			continue
		}
		lines = append(lines, all[i])
		if m := heredocStart.FindStringSubmatch(all[i]); m != nil {
			// Without an end line it was no heredoc.
			if end := m[1] + m[2] + m[3]; last[end] > i {
				for i++; strings.TrimSpace(all[i]) != end; i++ {
				}
			}
		}
	}
	text := strings.ReplaceAll(strings.Join(lines, ""), "\\\n", " ")
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '\\':
			if i++; i < len(text) {
				out.WriteByte(text[i])
			}
		case '\'':
			n := strings.IndexByte(text[i+1:], '\'')
			if n < 0 {
				return text
			}
			i += n + 1
			out.WriteByte('_')
		case '"':
			j := i + 1
			for j < len(text) && text[j] != '"' {
				if text[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(text) {
				return text
			}
			quoted := text[i+1 : j]
			out.WriteByte('_')
			if k := strings.IndexAny(quoted, "`$"); k >= 0 && (quoted[k] == '`' || strings.Contains(quoted, "$(")) {
				if quoted[k] == '$' {
					k = strings.Index(quoted, "$(")
				}
				out.WriteString(quoted[k:])
			}
			i = j
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

// SudoAsks reports whether sudo wants a password from this login: false for
// root, for a login that may do all it may without one, and without a sudo. A login that
// sudo still remembers (-k) does not count: some servers share it between
// sessions, and an earlier command may have opened it.
func SudoAsks(ctx context.Context, client *ssh.Client) (bool, error) {
	sess, err := openSession(ctx, client)
	if err != nil {
		return false, err
	}
	defer sess.Close()
	err = runSession(ctx, sess, `/bin/sh -c '[ "$(id -u)" = 0 ] || sudo -k -n -v'`)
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
		`sh|ash|dash|bash|zsh|ksh|ksh93|mksh|lksh|yash) exec "$SHELL" -c "eval \"shift;\$1\"; exit \$?" sh "$c" </dev/null;; ` +
		`"") exec /bin/sh -c "eval \"shift;\$1\"; exit \$?" sh "$c" </dev/null;; ` +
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
	state string // "", "in", "no", "none", "flood"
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
	if len(g.buf) > sudoTalkLimit {
		g.buf, g.state = g.buf[:sudoTalkLimit], "flood"
		close(g.decided)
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

// sudoTalkLimit is more than any lecture.
const sudoTalkLimit = 32 * 1024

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

// SudoUse is what RunCaptureSudo needs besides the command.
type SudoUse struct {
	Password string
	// Login names the account on the host: its commands open and close sudo one
	// at a time, so that a refused password is known before the next try.
	Login string
	// Turn is asked before anything starts, and again before the password and
	// before the command go out, which can be a while later; an error stops it.
	Turn func() error
	// Given is told that the password goes out: sudo asked for it.
	Given func()
	// Refused is told that sudo did not open, before the next one gets its turn.
	// Not about a call that ended before sudo asked.
	Refused func()
}

// RunCaptureSudo is RunCapture for a command that calls sudo: the login's
// password opens sudo first. Nothing runs when sudo does not take it or does
// not let the login in (ErrSudoRefused).
func RunCaptureSudo(ctx context.Context, client *ssh.Client, command string, use SudoUse) (string, error) {
	if strings.ContainsAny(use.Password, "\r\n\x00") || strings.Contains(command, "\x00") {
		return "", errors.New("the password or the command holds a character that cannot be sent")
	}
	login := sudoLoginOf(use.Login)
	if err := login.take(ctx); err != nil {
		return "", err
	}
	release := sync.OnceFunc(login.release)
	defer release()
	if use.Turn != nil {
		if err := use.Turn(); err != nil {
			return "", err
		}
	}
	openCtx, stop := context.WithTimeout(ctx, sudoAuthTimeout)
	defer stop()
	sess, err := openSession(openCtx, client)
	if err != nil {
		return "", err
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return "", err
	}
	var out headWriter
	taken := make(chan error, 1) // the error of a later Turn
	still := func() bool {
		if use.Turn == nil {
			return true
		}
		err := use.Turn()
		if err != nil {
			taken <- err // sudo gets no answer, or without the end mark nothing runs
		}
		return err == nil
	}
	g := &sudoGate{
		nonce: "sshtool-" + uuid.NewString(), password: use.Password, out: &out, decided: make(chan struct{}),
		answer: func(line string) {
			if !still() {
				_ = stdin.Close()
				return
			}
			if use.Given != nil {
				use.Given()
			}
			_, _ = stdin.Write([]byte(line))
		},
		giveUp: func() { _ = stdin.Close() },
	}
	sess.Stdout, sess.Stderr = &out, g
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	late := make(chan struct{})
	login.open++
	go func() {
		select {
		case <-g.decided:
			switch state, _, _ := g.result(); state {
			case "in":
				release()
				if still() {
					_, _ = io.WriteString(stdin, command+g.nonce+"-end")
				}
			case "flood":
				cancel()
			}
			_ = stdin.Close()
		case <-runCtx.Done():
		case <-time.After(sudoAuthTimeout):
			close(late)
			cancel() // the server may hold the session for as long as sudo hangs
		}
	}()
	runErr := runSession(runCtx, sess, sudoScript(g.nonce))
	state, asked, said := g.result()
	if state == "in" {
		release()
		login.closeSudo(client)
		select {
		case err := <-taken:
			return "", err
		default:
			return out.text(), runErr
		}
	}
	// Still this command's turn.
	login.open--
	if asked > 0 && login.open == 0 {
		endSharedSudo(client) // sudo may open yet, with nobody waiting
	}
	if use.Refused != nil && state != "none" && (asked > 0 || ctx.Err() == nil) {
		use.Refused()
	}
	select {
	case err := <-taken:
		return "", err
	default:
	}
	switch {
	case ctx.Err() != nil:
		return "", runErr
	case state == "flood":
		return "", fmt.Errorf("%w: the server sends too much before sudo asks%s", ErrSudoRefused, saidSuffix(said))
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

// sudoLogin is one account on one host. turn is held while a command opens or
// closes sudo there; open, the commands with an open sudo, belongs to it.
type sudoLogin struct {
	turn chan struct{}
	open int
}

// sudoLogins stays as large as the number of hosts sudo was used on.
var sudoLogins sync.Map // login -> *sudoLogin

func sudoLoginOf(login string) *sudoLogin {
	l, _ := sudoLogins.LoadOrStore(login, &sudoLogin{turn: make(chan struct{}, 1)})
	return l.(*sudoLogin)
}

func (l *sudoLogin) take(ctx context.Context) error {
	select {
	case l.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *sudoLogin) release() { <-l.turn }

// closeSudo counts a command out. The last one ends a sudo login that the
// server shares between sessions (timestamp_type=global): what is run later
// would find sudo open, asked about or not. Elsewhere there is nothing to end.
func (l *sudoLogin) closeSudo(client *ssh.Client) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = l.take(context.Background())
		defer l.release()
		if l.open--; l.open == 0 {
			endSharedSudo(client)
		}
	}()
	select {
	case <-done:
	case <-time.After(sudoCloseTimeout): // it goes on, the result does not wait
	}
}

const sudoCloseTimeout = 10 * time.Second

func endSharedSudo(client *ssh.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), sudoCloseTimeout)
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
	if r := []rune(said); len(r) > 500 {
		said = string(r[:500]) + "..."
	}
	return ": " + said
}
