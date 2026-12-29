package ssh

import (
	"context"
	"fmt"
	"sync"

	"golang.org/x/crypto/ssh"
)

// runCaptureLimit caps how much combined output RunCapture keeps, so a
// runaway command (an LLM ran `yes` or `cat` on a huge file) can't fill the
// app's memory or stream unbounded data back through the MCP bridge.
const runCaptureLimit = 256 * 1024 // 256 KB

// headWriter keeps the first bytes written to it and lets the rest pass, so
// that the command goes on. stdout and stderr write at the same time.
type headWriter struct {
	mu  sync.Mutex
	buf []byte
	cut bool
}

func (w *headWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	keep := min(len(p), runCaptureLimit-len(w.buf))
	w.buf = append(w.buf, p[:keep]...)
	w.cut = w.cut || keep < len(p)
	return len(p), nil
}

func (w *headWriter) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cut {
		return string(w.buf) + "\n...[output truncated]"
	}
	return string(w.buf)
}

// RunCapture runs a command on a fresh, non-PTY side session of client and
// returns the combined stdout+stderr, capped at runCaptureLimit. It never
// touches the interactive terminal - same pattern as FetchServerStats. Used by
// the MCP bridge's run tool. The command string is passed through verbatim;
// callers are responsible for the allowlist / approval gate. ctx ending (the
// client gave up on the call) closes the session.
func RunCapture(ctx context.Context, client *ssh.Client, command string) (string, error) {
	if client == nil {
		return "", fmt.Errorf("no live ssh client")
	}
	// Nothing starts for a call that is over, and a server that does not
	// answer the request for a session does not hold it.
	type opened struct {
		sess *ssh.Session
		err  error
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	got := make(chan opened, 1)
	go func() {
		s, err := client.NewSession()
		got <- opened{s, err}
	}()
	var sess *ssh.Session
	select {
	case o := <-got:
		if o.err != nil {
			return "", fmt.Errorf("run session: %w", o.err)
		}
		sess = o.sess
	case <-ctx.Done():
		go func() {
			if o := <-got; o.sess != nil { // it came late, or the connection ended
				_ = o.sess.Close()
			}
		}()
		return "", ctx.Err()
	}
	defer sess.Close()

	var out headWriter
	sess.Stdout, sess.Stderr = &out, &out
	ended := make(chan error, 1)
	go func() { ended <- sess.Run(command) }()
	select {
	case err := <-ended:
		if err != nil {
			// Return partial output alongside the error so the caller can surface
			// a non-zero exit's diagnostics.
			return out.text(), fmt.Errorf("exit: %w", err)
		}
		return out.text(), nil
	case <-ctx.Done():
		// The server ends the channel only once the command is gone, which it
		// may never be by itself: ask for that, and do not wait for it.
		_ = sess.Signal(ssh.SIGTERM)
		return out.text(), fmt.Errorf("the call ended before the command: %w", ctx.Err())
	}
}
