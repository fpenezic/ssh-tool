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
	sess, err := openSession(ctx, client)
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var out headWriter
	sess.Stdout, sess.Stderr = &out, &out
	// Partial output goes along with the error so the caller can surface a
	// non-zero exit's diagnostics.
	err = runSession(ctx, sess, command)
	return out.text(), err
}

// openSession opens a session on client. Nothing starts for a call that is
// over, and a server that does not answer the request does not hold it.
func openSession(ctx context.Context, client *ssh.Client) (*ssh.Session, error) {
	if client == nil {
		return nil, fmt.Errorf("no live ssh client")
	}
	type opened struct {
		sess *ssh.Session
		err  error
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	got := make(chan opened, 1)
	go func() {
		s, err := client.NewSession()
		got <- opened{s, err}
	}()
	select {
	case o := <-got:
		if o.err != nil {
			return nil, fmt.Errorf("run session: %w", o.err)
		}
		return o.sess, nil
	case <-ctx.Done():
		go func() {
			if o := <-got; o.sess != nil { // it came late, or the connection ended
				_ = o.sess.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// runSession runs command on sess until it or ctx ends.
func runSession(ctx context.Context, sess *ssh.Session, command string) error {
	ended := make(chan error, 1)
	go func() { ended <- sess.Run(command) }()
	select {
	case err := <-ended:
		if err != nil {
			return fmt.Errorf("exit: %w", err)
		}
		return nil
	case <-ctx.Done():
		// The server ends the channel only once the command is gone, which it
		// may never be by itself: ask for that, and do not wait for it.
		_ = sess.Signal(ssh.SIGTERM)
		return fmt.Errorf("the call ended before the command: %w", ctx.Err())
	}
}
