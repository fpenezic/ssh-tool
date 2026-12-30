// Package local manages in-app local-shell PTY sessions. Mirrors the
// shape of internal/ssh (Pool + Session + Scrollback) so the IPC layer
// and the frontend xterm consumer can treat both the same. No SSH
// machinery; spawns a subprocess (bash / zsh / powershell / wsl …)
// through github.com/aymanbagabas/go-pty which abstracts over the
// platform PTY (creack/pty on Unix, ConPTY on Windows).
package local

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ssh-tool/internal/cmdmarks"
	"ssh-tool/internal/initcmd"
	"ssh-tool/internal/outbatch"

	pty "github.com/aymanbagabas/go-pty"
)

// SessionID matches the shape used by the ssh package - opaque
// string assigned by the IPC layer.
type SessionID = string

// Session is one running local shell. The lifecycle is owned by the
// pool: caller creates via Spawn, the read goroutine pumps output
// into the OutputSink set on the session, and a single Close() (or
// the child exiting) tears everything down.
type Session struct {
	ID      string
	Kind    string // "bash" | "zsh" | "powershell" | "cmd" | "wsl" | "sh"
	Display string // human-readable label for the tab (e.g. "bash", "Ubuntu (WSL)")

	// ConnectionID and Name identify the saved connection that opened this
	// shell; both empty for an ad-hoc shell. Set by the App after Spawn.
	// Kept here because a window that did not open the tab (a detached
	// one, or the main window after a reload) rebuilds it from the
	// backend alone, and without them a saved connection came back as
	// its bare shell kind with no icon.
	ConnectionID string
	Name         string

	pty  pty.Pty
	cmd  *pty.Cmd
	done chan struct{}

	// initialCommand is written to the PTY once, right after Start, when
	// non-empty. See SpawnRequest.InitialCommand.
	initialCommand string
	// initialCommandDelay pauses between the lines of a multi-line
	// initialCommand. See SpawnRequest.InitialCommandLineDelayMs.
	initialCommandDelay time.Duration

	mu         sync.Mutex
	writeMu    sync.Mutex // serialises Write; see Write
	closedOnce sync.Once
	onClose    func(sessionID string)

	scrollback scrollbackBuf
	// cmdMarks records where in the output stream each command was run;
	// see internal/cmdmarks.
	cmdMarks cmdmarks.Log

	// outputSink is the App-supplied callback that forwards every PTY
	// chunk to the frontend (over the same `pty_output:<id>` event
	// the SSH layer uses). Set immediately after Spawn before the
	// pump goroutine starts.
	outputSink func(data []byte, cum uint64)

	// pumped closes once the pump has handed out everything; nil until Start.
	pumped chan struct{}
	// busy: the pump is handing output on. idleSince (unix nanoseconds): when it
	// last went back to reading.
	busy      atomic.Bool
	idleSince atomic.Int64
}

// SpawnRequest configures a new local session.
type SpawnRequest struct {
	// Kind picks the shell. Recognised values per-platform:
	//   linux:  "bash", "zsh", "sh", "" (auto -> $SHELL / bash / sh)
	//   darwin: "zsh", "bash", "sh", "" (auto -> $SHELL / zsh / bash)
	//   windows:"powershell", "cmd", "wsl", "" (auto -> wsl if present,
	//           else powershell, else cmd)
	Kind string

	// Cols / Rows are the initial PTY dimensions. Defaults 120x32.
	Cols, Rows uint16

	// Dir is the working directory the shell starts in. Empty keeps
	// the process default (the app's own cwd). On Windows this works
	// for the wsl kind too: wsl.exe inherits the Windows cwd and maps
	// it to the /mnt/... equivalent itself.
	Dir string

	// InitialCommand is written to the shell's stdin (with a trailing
	// newline) right after it starts, so it auto-runs and lands in the
	// user's own scrollback - identical semantics to the SSH layer's
	// InitialCommand. Empty runs nothing. This is what turns a saved
	// "local" connection into a telnet client / serial console / REPL /
	// "claude" launcher: the command IS the connection.
	InitialCommand string

	// InitialCommandLineDelayMs pauses between the lines of a multi-line
	// InitialCommand. 0 sends them back to back, which is what this did
	// before the setting existed. A pause is what makes a line that
	// replaces the shell work: "sudo su - user" hands the terminal to a new
	// shell, and the follow-up lines have to wait for it.
	InitialCommandLineDelayMs uint32

	// Env, PathDir and WSLDir are the way to the app's connections
	// (internal/shellssh): variables for the shell, and a directory in front
	// of its PATH. WSL gets neither PATH nor plain paths from Windows, so
	// there a script from WSLDir starts the shell instead. RCDir has the start
	// files that read the user's and add the names for the Tab key.
	Env                    map[string]string
	PathDir, WSLDir, RCDir string
}

// Spawn creates a new Session and starts the child. The caller is
// expected to set the output sink + on-close callback before invoking
// Start() so no chunk is lost.
func Spawn(req SpawnRequest) (*Session, error) {
	if req.Cols == 0 {
		req.Cols = 120
	}
	if req.Rows == 0 {
		req.Rows = 32
	}

	kind, name, args, display, err := resolveShell(req.Kind)
	if err != nil {
		return nil, err
	}

	p, err := pty.New()
	if err != nil {
		return nil, err
	}
	if err := p.Resize(int(req.Cols), int(req.Rows)); err != nil {
		_ = p.Close()
		return nil, err
	}

	dir, dirArgs := resolveStartDir(kind, req.Dir)
	args = append(args, dirArgs...)
	if kind == "wsl" && req.WSLDir != "" {
		args = append(args, wslEnter()...)
	} else if req.RCDir != "" {
		args = append(args, startFiles(name, req.RCDir)...)
	}

	// With cmd.Dir set, a relative executable name is resolved against
	// that directory instead of PATH (documented os/exec semantics that
	// go-pty mirrors) - "wsl.exe" would be looked up as
	// <dir>\wsl.exe and fail. Pin the shell to its absolute path
	// before the Dir assignment below.
	if dir != "" && !filepath.IsAbs(name) {
		if abs, err := exec.LookPath(name); err == nil {
			name = abs
		}
	}

	cmd := p.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(shellEnv(os.Environ(), kind, name, req),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)

	if err := cmd.Start(); err != nil {
		_ = p.Close()
		return nil, err
	}

	sess := &Session{
		Kind:                kind,
		Display:             display,
		pty:                 p,
		cmd:                 cmd,
		done:                make(chan struct{}),
		initialCommand:      strings.TrimSpace(req.InitialCommand),
		initialCommandDelay: time.Duration(req.InitialCommandLineDelayMs) * time.Millisecond,
	}
	return sess, nil
}

// Pid is the shell's process.
func (s *Session) Pid() int { return s.cmd.Process.Pid }

// Start kicks off the output pump goroutine. Call after SetOutputSink
// + SetOnClose so the first byte isn't dropped on the floor.
func (s *Session) Start() {
	pumped := make(chan struct{})
	s.mu.Lock()
	s.pumped = pumped
	s.mu.Unlock()
	go func() {
		defer close(pumped)
		s.pumpOutput()
	}()
	go s.waitAndClose()
	// Auto-run the connection's initial command (telnet ..., claude,
	// screen /dev/ttyUSB0, ...). The shell buffers stdin, so writing right
	// after Start is safe even before the first prompt renders; the newline
	// runs it once the shell is ready. Fire-and-forget via Write so the
	// writeMu serialisation with keystrokes is respected.
	//
	// Terminate with CR, not LF: that is what a real Enter keypress sends,
	// and ConPTY's line reader (PowerShell, cmd) acts on CR only - an LF
	// rendered the command and left the cursor sitting above it, waiting for
	// the user to press Enter themselves. Unix PTYs accept CR as Enter too
	// (ICRNL maps it to NL), so this is correct on every platform.
	if s.initialCommand != "" {
		// Multi-line commands are sent a line at a time; initcmd.Send owns the
		// splitting, the blank-line skipping and the optional pause, shared
		// with the SSH path. The CR terminator is this path's own, per the
		// note above.
		write := func(b []byte) error { return s.Write(b) }
		if s.initialCommandDelay <= 0 {
			initcmd.Send(context.Background(), s.initialCommand, 0, "\r", write)
			return
		}
		// With a pause, Start must not block: it is called on the spawn path
		// and the tab would not render until the last line went out. s.done
		// ends the sequence if the shell exits mid-way.
		go func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				select {
				case <-s.done:
					cancel()
				case <-ctx.Done():
				}
			}()
			initcmd.Send(ctx, s.initialCommand, s.initialCommandDelay, "\r", write)
		}()
	}
}

func (s *Session) pumpOutput() {
	// 8 KiB, matching the SSH pump - and deliberately, not incidentally.
	//
	// Wails beta.8 splits event delivery at maxInlineEventPayload (8192
	// bytes of JSON): anything larger is parked host-side and fetched over
	// HTTP, chained on window._wails.__eq so it stays ordered; anything
	// smaller is spliced into the JS-eval queue. A 4 KiB read base64-encodes
	// to ~5.5 KB and therefore took the INLINE path, while the SSH pump's
	// 8 KiB read (~10.9 KB encoded) took the fetch path.
	//
	// That was the only structural difference between the two, and it lines
	// up with the report: a Claude Code session in a LOCAL tab lost
	// scrollback lines after being backgrounded, while the same thing over
	// SSH to the same WSL box did not reproduce. See gotcha 49.
	buf := make([]byte, 8192)
	// Bursts go out as a few large events instead of one per read; see
	// internal/outbatch.
	out := outbatch.New(func(chunk []byte) {
		cum := s.scrollback.append(chunk)
		// Read the sink under the lock: SetOutputSink writes it under
		// s.mu, and an unsynchronised read here is a data race (-race
		// flags it). Benign in practice today - the sink is installed
		// before the pump starts - but a correctness fix, and load-bearing
		// once a second consumer (session sharing) is involved. The lock
		// is dropped before calling the sink so a slow sink can't stall
		// SetOutputSink.
		s.mu.Lock()
		sink := s.outputSink
		s.mu.Unlock()
		if sink != nil {
			sink(chunk, cum)
		}
	})
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.busy.Store(true)
			// Copied: an immediate emit hands this slice to the sink,
			// which may keep it.
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			out.Push(chunk)
			s.idleSince.Store(time.Now().UnixNano())
			s.busy.Store(false)
		}
		if err != nil {
			out.Close()
			if !errors.Is(err, io.EOF) {
				log.Printf("local session %s: pty read: %v", s.ID, err)
			}
			return
		}
	}
}

func (s *Session) waitAndClose() {
	_ = s.cmd.Wait()
	s.awaitOutput()
	s.closeOnce()
}

const (
	outputQuiet   = 50 * time.Millisecond
	outputMaxWait = 2 * time.Second
)

// awaitOutput lets the pump read what the shell wrote last: closing the PTY
// throws away what is still in it. The read does not always end with the shell
// (ConPTY, a program left in the background), so a short silence is enough.
func (s *Session) awaitOutput() {
	s.mu.Lock()
	pumped := s.pumped
	s.mu.Unlock()
	if pumped == nil {
		return
	}
	began := time.Now()
	for time.Since(began) < outputMaxWait {
		select {
		case <-pumped:
			return
		case <-time.After(outputQuiet / 5):
		}
		if !s.busy.Load() && time.Since(began) > outputQuiet && time.Since(time.Unix(0, s.idleSince.Load())) > outputQuiet {
			return
		}
	}
}

func (s *Session) closeOnce() {
	s.closedOnce.Do(func() {
		_ = s.pty.Close()
		// The close hook ends a recording, so what was read goes out first.
		s.mu.Lock()
		pumped := s.pumped
		s.mu.Unlock()
		if pumped != nil {
			select {
			case <-pumped:
			case <-time.After(outputMaxWait):
			}
		}
		close(s.done)
		s.mu.Lock()
		fn := s.onClose
		s.mu.Unlock()
		if fn != nil {
			fn(s.ID)
		}
	})
}

// SetOutputSink registers the callback the pump uses for every PTY
// chunk. cum is the cumulative byte counter (same semantics as the
// SSH Session).
func (s *Session) SetOutputSink(fn func(data []byte, cum uint64)) {
	s.mu.Lock()
	s.outputSink = fn
	s.mu.Unlock()
}

// SetOnClose registers a callback fired when the session ends
// (whether the user closed it, the shell exited, or PTY failed).
func (s *Session) SetOnClose(fn func(string)) {
	s.mu.Lock()
	s.onClose = fn
	s.mu.Unlock()
}

// Write forwards keystrokes from the frontend into the shell. Serialised for
// the same reason as the SSH Session.Write: with session sharing a full-control
// guest is a second concurrent writer, and interleaved pty.Write calls would
// tear multi-byte input. Dedicated mutex, not s.mu (which is held across the
// sink call in pumpOutput).
// WriteCommand is Write for input that runs a command (it carries Enter):
// the mark is taken first, so it points at the command line and not at the
// output the command is about to produce.
func (s *Session) WriteCommand(data []byte) error {
	s.cmdMarks.Add(s.scrollback.total(), time.Now().UnixMilli())
	return s.Write(data)
}

// CommandMarks returns the commands run within output positions [from, to].
func (s *Session) CommandMarks(from, to uint64) []cmdmarks.Mark {
	return s.cmdMarks.Between(from, to)
}

func (s *Session) Write(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.pty.Write(data)
	return err
}

// Resize updates the PTY dimensions in response to xterm fit().
func (s *Session) Resize(cols, rows uint16) error {
	return s.pty.Resize(int(cols), int(rows))
}

// Disconnect closes the PTY and waits for the pump to exit.
func (s *Session) Disconnect() {
	s.closeOnce()
}

// Scrollback snapshots the buffered output + cumulative watermark
// for newly mounted terminals (UI reload, detach-redock).
func (s *Session) Scrollback() ([]byte, uint64) {
	return s.scrollback.snapshot()
}

// Done returns a channel that closes once the session is torn down.
func (s *Session) Done() <-chan struct{} { return s.done }

// resolveShell picks the actual binary + args per platform + kind.
// Returns (canonicalKind, name, args, displayLabel, err).
func resolveShell(kind string) (string, string, []string, string, error) {
	switch runtime.GOOS {
	case "linux":
		switch kind {
		case "", "auto":
			if s := os.Getenv("SHELL"); s != "" {
				return "shell", s, nil, baseName(s), nil
			}
			if _, err := exec.LookPath("bash"); err == nil {
				return "bash", "bash", nil, "bash", nil
			}
			return "sh", "sh", nil, "sh", nil
		case "bash", "zsh", "sh", "fish":
			path, err := exec.LookPath(kind)
			if err != nil {
				return "", "", nil, "", err
			}
			return kind, path, nil, kind, nil
		}
	case "darwin":
		switch kind {
		case "", "auto":
			if s := os.Getenv("SHELL"); s != "" {
				return "shell", s, nil, baseName(s), nil
			}
			if _, err := exec.LookPath("zsh"); err == nil {
				return "zsh", "zsh", nil, "zsh", nil
			}
			return "bash", "bash", nil, "bash", nil
		case "bash", "zsh", "sh", "fish":
			path, err := exec.LookPath(kind)
			if err != nil {
				return "", "", nil, "", err
			}
			return kind, path, nil, kind, nil
		}
	case "windows":
		switch kind {
		case "", "auto":
			if _, err := exec.LookPath("wsl.exe"); err == nil {
				return "wsl", "wsl.exe", nil, "WSL", nil
			}
			if _, err := exec.LookPath("powershell.exe"); err == nil {
				return "powershell", "powershell.exe", nil, "PowerShell", nil
			}
			return "cmd", "cmd.exe", nil, "Command Prompt", nil
		case "powershell":
			return "powershell", "powershell.exe", nil, "PowerShell", nil
		case "cmd":
			return "cmd", "cmd.exe", nil, "Command Prompt", nil
		case "wsl":
			return "wsl", "wsl.exe", nil, "WSL", nil
		}
	}
	return "", "", nil, "", errors.New("unsupported shell kind for this platform")
}

// resolveStartDir decides where a shell begins, and by which of the two
// available mechanisms it gets there.
//
// WSL does not respond to the obvious one. A plain `wsl.exe` INHERITS
// the Windows working directory and maps it to the /mnt/... equivalent,
// so launching from the app's own install directory drops the user in
// /mnt/c/Users/<name>/AppData/Local/Programs/ssh-tool. Setting cmd.Dir
// cannot fix that: every Windows path maps to some /mnt/... path, and
// the Linux home is not reachable through that mapping at all. The fix
// is wsl.exe's own flag - `--cd ~` starts in the distro's home, and
// `--cd <abs>` takes either a Linux path or a Windows one (measured:
// `--cd /tmp` -> /tmp, `--cd C:\Users` -> /mnt/c/Users, and an
// unreadable path logs a chdir error and lands in / rather than
// failing the spawn).
//
// Everything else takes cmd.Dir: PowerShell, cmd.exe and the Unix
// shells all honour the working directory they are started with.
//
// Returns (dir, args): dir goes to cmd.Dir (may be empty), args are
// appended to the shell's own argv (may be nil).
func resolveStartDir(kind, requested string) (string, []string) {
	if kind == "wsl" {
		// An explicit request wins, and is passed through untouched:
		// the user may legitimately mean a Linux path (/srv/app), which
		// os.Stat on the Windows side could not verify anyway.
		if requested != "" {
			return "", []string{"--cd", requested}
		}
		return "", []string{"--cd", "~"}
	}

	if requested != "" {
		if st, err := os.Stat(requested); err == nil && st.IsDir() {
			return requested, nil
		}
		// A vanished or invalid directory falls through to the default
		// rather than failing the spawn - better a shell in the wrong
		// place than no shell.
	}

	// Default: the user's home, which is what every other terminal on
	// the system does. Without this the shell inherits the app's own
	// cwd, i.e. wherever the executable happens to live.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	return "", nil
}

func baseName(p string) string {
	// trim path; keep just the executable name for the tab label
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[i+1:]
		}
	}
	return p
}
