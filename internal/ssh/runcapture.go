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
	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("run session: %w", err)
	}
	defer sess.Close()
	defer context.AfterFunc(ctx, func() { _ = sess.Close() })()

	var out headWriter
	sess.Stdout, sess.Stderr = &out, &out
	if err := sess.Run(command); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// Return partial output alongside the error so the caller can surface a
		// non-zero exit's diagnostics.
		return out.text(), fmt.Errorf("exit: %w", err)
	}
	return out.text(), nil
}
