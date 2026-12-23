package ssh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

// LogTailSource selects what the tail streams.
type LogTailKind string

const (
	// LogTailJournal streams `journalctl -f` for a unit (or the whole
	// journal when Unit is empty).
	LogTailJournal LogTailKind = "journal"
	// LogTailFile streams `tail -F` on a path (follows across rotation).
	LogTailFile LogTailKind = "file"
	// LogTailContainer streams `<engine> logs -f` for one container.
	LogTailContainer LogTailKind = "container"
	// LogTailCompose streams `<engine> compose -p <project> logs -f` for a whole
	// compose stack (all services, each line prefixed with the service name).
	LogTailCompose LogTailKind = "compose"
)

// LogTailOptions describes a single tail. Sudo handling mirrors tcpdump: many
// logs (journal, /var/log/*) need root, so the same root/sudo probe drives the
// prefix. The command is composed on the backend from these fields - Unit /
// Path are shell-quoted, never interpolated raw.
type LogTailOptions struct {
	Kind LogTailKind
	Unit string // journal unit, e.g. "nginx" ("" = whole journal)
	Path string // file path for tail -F
	// Lines seeds the view with the last N lines before following (journal
	// -n, tail -n). 0 uses a sensible default.
	Lines int
	// Container-log fields (Kind == container / compose). Engine is the resolved
	// binary ("docker" | "podman"); empty defaults to "docker". Container is the
	// container id/name; Project is the compose project name.
	Engine    string
	Container string
	Project   string
}

// LogTailLine is one streamed log line with its 1-based sequence number (the
// ring watermark a re-attaching window dedupes against).
type LogTailLine struct {
	Text string `json:"text"`
	Seq  int64  `json:"seq"`
}

// LogTailLifecycleHandler signals state changes: "needs_password" (sudo
// waits for one), "started", "reconnecting" (exec session dropped, client
// still alive), "failed" (the command never ran properly, msg says why) and
// "ended" (client dead). The last one is also kept on the handle, see
// State: a window learns the tail's id only after it was started, so an
// event sent before that is one nobody hears.
type LogTailLifecycleHandler func(event string, msg string)

// sudoPrompt is the password prompt sudo is told to print on stderr. Seeing it
// tells the app that sudo is waiting, and seeing it again that the password
// was refused. Each tail adds a random part: the log itself may hold any text.
const sudoPrompt = "ssh-tool:sudo-password"

// logTailRingCap bounds the server-side line history kept per tail so a window
// attaching after a detach recovers what it missed. As many as the window can
// ask for up front.
const logTailRingCap = 5000

// LogTailHandle is an active tail. Mirrors TcpdumpHandle: a UUID, a bounded
// server-side ring with a monotonic cum watermark, sudo password channel, and
// a cancel that stops the auto-reconnect loop.
type LogTailHandle struct {
	ID       string
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	awaitPwd chan string // buffered (1)
	done     chan struct{}

	// sudo's password: savedPwd looks one up when sudo first asks, pwd is the
	// one last sent, used again when the stream reconnects.
	savedPwd func() string
	pwdMu    sync.Mutex
	pwd      string

	ringMu sync.Mutex
	ring   []LogTailLine
	cum    int64
	state  string
	msg    string

	// Opts records the tail parameters so a re-attaching window can show
	// what's running (unit / path).
	Opts LogTailOptions
}

func (h *LogTailHandle) appendRing(text string) LogTailLine {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	h.cum++
	ln := LogTailLine{Text: text, Seq: h.cum}
	h.ring = append(h.ring, ln)
	if len(h.ring) > logTailRingCap {
		h.ring = h.ring[len(h.ring)-logTailRingCap:]
	}
	return ln
}

// Since returns the retained lines after seq, and the current cumulative
// count. Safe from any goroutine.
func (h *LogTailHandle) Since(seq int64) ([]LogTailLine, int64) {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	n := min(h.cum-seq, int64(len(h.ring)))
	if n <= 0 {
		return nil, h.cum
	}
	return append([]LogTailLine(nil), h.ring[int64(len(h.ring))-n:]...), h.cum
}

// State returns the last lifecycle event and its message.
func (h *LogTailHandle) State() (event, msg string) {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	return h.state, h.msg
}

// Done is closed once the tail is over, stopped or not.
func (h *LogTailHandle) Done() <-chan struct{} { return h.done }

// Snapshot returns a copy of the retained line history and the current
// cumulative count. Safe from any goroutine.
func (h *LogTailHandle) Snapshot() ([]LogTailLine, int64) {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	out := make([]LogTailLine, len(h.ring))
	copy(out, h.ring)
	return out, h.cum
}

// ProvidePassword feeds a sudo password to a tail waiting on one. Non-blocking.
func (h *LogTailHandle) ProvidePassword(pass string) {
	select {
	case h.awaitPwd <- pass:
	default:
	}
}

// Stop cancels the tail (and its reconnect loop) idempotently.
func (h *LogTailHandle) Stop() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.mu.Unlock()
	if h.cancel != nil {
		h.cancel()
	}
}

// buildLogTailCommand composes the shell command from the options. Unit / Path
// are shell-quoted. Sudo prefix is applied by the caller based on the probe.
func buildLogTailCommand(opts LogTailOptions) (string, error) {
	lines := opts.Lines
	if lines <= 0 {
		lines = 200
	}
	switch opts.Kind {
	case LogTailJournal:
		// -f follow, -n seed, --no-pager, -o short-iso for compact stamps.
		cmd := fmt.Sprintf("journalctl -f -n %d --no-pager -o short-iso", lines)
		if strings.TrimSpace(opts.Unit) != "" {
			cmd += " -u " + shellQuote(opts.Unit)
		}
		return cmd, nil
	case LogTailFile:
		if strings.TrimSpace(opts.Path) == "" {
			return "", fmt.Errorf("file path required")
		}
		// -F follows across truncation/rotation; -n seeds the tail.
		return fmt.Sprintf("tail -n %d -F %s", lines, shellQuote(opts.Path)), nil
	case LogTailContainer:
		if strings.TrimSpace(opts.Container) == "" {
			return "", fmt.Errorf("container required")
		}
		engine := containerEngine(opts.Engine)
		// -f follow, --tail seed. Container name/id is shell-quoted.
		return fmt.Sprintf("%s logs -f --tail %d %s", engine, lines, shellQuote(opts.Container)), nil
	case LogTailCompose:
		if strings.TrimSpace(opts.Project) == "" {
			return "", fmt.Errorf("compose project required")
		}
		engine := containerEngine(opts.Engine)
		// `<engine> compose -p <project> logs -f` fans in every service; each
		// line comes prefixed with the service name.
		return fmt.Sprintf("%s compose -p %s logs -f --tail %d", engine, shellQuote(opts.Project), lines), nil
	default:
		return "", fmt.Errorf("unknown log tail kind %q", opts.Kind)
	}
}

// containerEngine returns the engine binary to invoke, defaulting to docker and
// rejecting anything unexpected (defence against an injected engine string).
func containerEngine(engine string) string {
	switch strings.TrimSpace(engine) {
	case "podman":
		return "podman"
	default:
		return "docker"
	}
}

// The checks behind logTailNeedsRoot. The file check calls a
// file that is not there readable when its nearest directory can be searched:
// tail then waits for it, and a password would find no more. With a sudo that
// asks nothing ($2) root waits for it, who can read it whatever its mode is.
const (
	fileReadableScript = `p=$1; [ -r "$p" ] && exit 0; [ -e "$p" ] && exit 1; [ "$2" = sudo ] && exit 1; ` +
		`d=$(dirname -- "$p"); while [ ! -e "$d" ]; do n=$(dirname -- "$d"); [ "$n" = "$d" ] && exit 1; d=$n; done; [ -x "$d" ]`
	journalReadableScript = `for f in /var/log/journal/*/system.journal /run/log/journal/*/system.journal; do [ -r "$f" ] && exit 0; done; exit 1`
)

// logTailNeedsRoot tells whether the login itself cannot read the log. sh -c
// because the login shell may not be a POSIX one.
func logTailNeedsRoot(ctx context.Context, client *ssh.Client, opts LogTailOptions, freeSudo bool) bool {
	var probe string
	switch opts.Kind {
	case LogTailFile:
		probe = "sh -c " + shellQuote(fileReadableScript) + " sh " + shellQuote(opts.Path)
		if freeSudo {
			probe += " sudo"
		}
	case LogTailJournal:
		probe = "sh -c " + shellQuote(journalReadableScript)
	default:
		probe = containerEngine(opts.Engine) + " version --format '{{.Server.Version}}'"
	}
	ok, _ := runProbeCtx(ctx, client, probe)
	return !ok
}

// StartLogTail launches a follow stream over the SSH client and keeps it alive
// across exec-session drops (as long as the client itself is up) by
// re-running the command. The log is read as the login user when that works,
// through sudo otherwise; savedPwd (may be nil) is asked for a password when
// sudo wants one. Lines go to the handle's ring (Since), state to
// onLifecycle. Returns immediately with a handle; the stream runs on a
// background goroutine.
func StartLogTail(
	client *ssh.Client,
	rootUser, sudoNoPwd bool,
	opts LogTailOptions,
	savedPwd func() string,
	onLifecycle LogTailLifecycleHandler,
) (*LogTailHandle, error) {
	baseCmd, err := buildLogTailCommand(opts)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	h := &LogTailHandle{
		ID:       uuid.New().String(),
		cancel:   cancel,
		awaitPwd: make(chan string, 1),
		done:     make(chan struct{}),
		savedPwd: savedPwd,
		Opts:     opts,
	}
	signal := func(event, msg string) {
		h.ringMu.Lock()
		h.state, h.msg = event, msg
		h.ringMu.Unlock()
		onLifecycle(event, msg)
	}

	go func() {
		defer close(h.done)
		defer cancel()
		cmd, prompt := baseCmd, "" // prompt "" = sudo has nothing to ask
		fallback := ""
		if !rootUser && logTailNeedsRoot(ctx, client, opts, sudoNoPwd) {
			if sudoNoPwd {
				cmd = "sudo -n " + baseCmd
				if opts.Kind == LogTailFile {
					fallback = baseCmd // sudo may allow some commands only
				}
			} else {
				prompt = sudoPrompt + ":" + uuid.NewString()
				cmd = "sudo -S -p '" + prompt + "' " + baseCmd
			}
		}
		for attempt := 0; ; attempt++ {
			if ctx.Err() != nil {
				return
			}
			res := h.runOnce(ctx, client, cmd, prompt, signal)
			if ctx.Err() != nil {
				return
			}
			// The exec session ended. If the SSH client is still usable,
			// reconnect and resume; otherwise give up.
			if !clientAlive(client) {
				signal("ended", "connection lost")
				return
			}
			if attempt == 0 && res.neverRan && fallback != "" {
				cmd, fallback, attempt = fallback, "", -1
				continue
			}
			if attempt == 0 && res.neverRan {
				signal("failed", res.reason())
				return
			}
			signal("reconnecting", fmt.Sprintf("log stream dropped%s, reconnecting", tailErrSuffix(res.err)))
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()

	return h, nil
}

// tailRun is how one exec session ended.
type tailRun struct {
	err error
	// neverRan: it failed at once and without a line of log, so running it
	// again would only fail again (no such container, not in sudoers, wrong
	// password).
	neverRan bool
	lastErr  string // last line of stderr
}

func (r tailRun) reason() string {
	if r.lastErr != "" {
		return r.lastErr
	}
	return r.err.Error()
}

// runOnce opens one exec session and streams until it ends or ctx cancels.
func (h *LogTailHandle) runOnce(ctx context.Context, client *ssh.Client, cmd, prompt string, signal LogTailLifecycleHandler) tailRun {
	sess, err := client.NewSession()
	if err != nil {
		return tailRun{err: err}
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return tailRun{err: err}
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return tailRun{err: err}
	}
	// journalctl/tail write nothing useful to stderr except the occasional
	// warning, and container logs carry the program's own stderr there; fold
	// it into the stream so the user sees it.
	stderr, err := sess.StderrPipe()
	if err != nil {
		return tailRun{err: err}
	}
	if err := sess.Start(cmd); err != nil {
		return tailRun{err: err}
	}
	signal("started", "")

	// Closes the session out from under the scanners, so a Stop unblocks the
	// goroutine promptly, and ends a wait for a password with the run.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-runCtx.Done()
		_ = sess.Close()
	}()

	var (
		mu      sync.Mutex
		waiting bool // for a password
		since   = time.Now()
		got     bool // a line of stdout
		over    bool // the run ended: a late answer has nothing to say
		lastErr string
	)
	tell := func(event, msg string) {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			signal(event, msg)
		}
	}
	// answer sends sudo a password: the known one the first time it asks,
	// then what the user types.
	answer := func(ask int) {
		pass, typed := "", false
		if ask == 1 {
			h.pwdMu.Lock()
			pass = h.pwd
			h.pwdMu.Unlock()
			if pass == "" && h.savedPwd != nil {
				pass = h.savedPwd()
			}
		}
		if pass == "" {
			select { // an answer to an earlier question
			case <-h.awaitPwd:
			default:
			}
			msg := ""
			if ask > 1 {
				msg = "sudo did not accept the password"
			}
			tell("needs_password", msg)
			select {
			case pass = <-h.awaitPwd:
				typed = true
			case <-runCtx.Done():
				return
			}
		}
		h.pwdMu.Lock()
		h.pwd = pass
		h.pwdMu.Unlock()
		mu.Lock()
		waiting, since = false, time.Now()
		mu.Unlock()
		if typed {
			tell("started", "")
		}
		_, _ = stdin.Write([]byte(pass + "\n"))
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sc := newLineScanner(stdout)
		for sc.Scan() {
			mu.Lock()
			got = true
			mu.Unlock()
			h.appendRing(sc.Text())
		}
	}()
	go func() {
		defer wg.Done()
		sc := newLineScanner(stderr)
		if prompt != "" {
			sc.Split(splitPrompt(prompt))
		}
		asked := 0
		blank, sorry := false, false // sudo's own words may follow a prompt
		for sc.Scan() {
			line := sc.Text()
			if prompt != "" && strings.Contains(line, prompt) {
				asked++
				blank, sorry = true, true
				mu.Lock()
				waiting = true
				mu.Unlock()
				go answer(asked)
				continue
			}
			// A line end after the typed password, and the refusal: right
			// after a prompt and once each. The rest is the log's.
			switch t := strings.TrimSpace(line); {
			case blank && t == "":
				blank = false
				continue
			case sorry && t == "Sorry, try again.":
				sorry = false
				continue
			}
			blank, sorry = false, false
			mu.Lock()
			lastErr = line
			mu.Unlock()
			h.appendRing(line)
		}
	}()
	wg.Wait()
	err = sess.Wait()

	mu.Lock()
	defer mu.Unlock()
	over = true
	var exit *ssh.ExitError
	return tailRun{
		err:      err,
		neverRan: errors.As(err, &exit) && !got && (waiting || time.Since(since) < 10*time.Second),
		lastErr:  strings.TrimSpace(lastErr),
	}
}

// splitPrompt splits into lines, and right after a sudo prompt, which has no
// line end.
func splitPrompt(prompt string) bufio.SplitFunc {
	return func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.Index(data, []byte(prompt)); i >= 0 {
			if nl := bytes.IndexByte(data, '\n'); nl < 0 || nl > i {
				end := i + len(prompt)
				return end, data[:end], nil
			}
		}
		return bufio.ScanLines(data, atEOF)
	}
}

func newLineScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	return sc
}

// clientAlive reports whether the SSH client can still open a session. A cheap
// keepalive-style probe: opening + closing a session round-trips the transport.
func clientAlive(client *ssh.Client) bool {
	sess, err := client.NewSession()
	if err != nil {
		return false
	}
	_ = sess.Close()
	return true
}

func tailErrSuffix(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}
