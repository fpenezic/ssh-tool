package ssh

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Needs a server with sudo: SUDOTEST_SSH=host:port, SUDOTEST_PASSWORD, and
// SUDOTEST_USERS, logins that may sudo with that password. Optional:
// SUDOTEST_NOPASSWD (a login whose sudo asks nothing), SUDOTEST_NOSUDO (one
// that may not sudo). An sshd in a container will do.
func TestLiveRunCaptureSudo(t *testing.T) {
	addr, pw := os.Getenv("SUDOTEST_SSH"), os.Getenv("SUDOTEST_PASSWORD")
	if addr == "" {
		t.Skip("SUDOTEST_SSH not set")
	}
	dial := func(t *testing.T, user string) *ssh.Client {
		c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(pw)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	try := func(ctx context.Context, c *ssh.Client, cmd, pw string) (string, error) {
		return RunCaptureSudo(ctx, c, cmd, SudoUse{Password: pw, Login: c.User()})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	t.Cleanup(cancel) // after the parallel ones
	for user := range strings.FieldsSeq(os.Getenv("SUDOTEST_USERS")) {
		t.Run(user, func(t *testing.T) {
			t.Parallel()
			c := dial(t, user)
			if asks, err := SudoAsks(ctx, c); !asks || err != nil {
				t.Fatal("sudo asks nothing here", err)
			}
			for _, tc := range []struct{ cmd, want string }{
				{"sudo id -u", "0\n"},
				{"cd /tmp && sudo id -u && pwd", "0\n/tmp\n"},
				{"sudo id -u; sudo id -u", "0\n0\n"},
				{"sudo printf '%s\\n' 'a\\b' | tr a-z A-Z", "A\\B\n"},
				{"sudo sh -c 'echo \"$(id -u)\"; (id -u; id -u)'", "0\n0\n0\n"},
				{"echo 'it''s!' \"$(sudo id -u)\"", "its! 0\n"},
				{"sudo id -u\necho two", "0\ntwo\n"},
				{"sudo cat; echo end", "end\n"}, // no input, nothing left in it
				{"echo x >&2; sudo id -u", "x\n0\n"},
				{"sudo id -u # last", "0\n"},
				{"echo a b | sudo awk \"{print \\$2}\"; sudo sh -c \"echo [$1]\"", "b\n[]\n"},
				{"echo ž 100%; sudo id -u", "ž 100%\n0\n"},
			} {
				out, err := try(ctx, c, tc.cmd, pw)
				if strings.Contains(tc.cmd, "$(sudo") && SudoNoTicket(out) || strings.Contains(out, "fish: Unsupported") || strings.Contains(out, "fish: $(") ||
					strings.Contains(user, "csh") && strings.ContainsAny(tc.cmd, "$&") {
					continue // an older bash starts it from a subshell; an older fish knows neither && nor $(), csh no >&2
				}
				if err != nil || out != tc.want {
					t.Errorf("%q = %q, %v; want %q", tc.cmd, out, err, tc.want)
				}
			}
			if out, err := try(ctx, c, "sudo false", pw); err == nil || !strings.Contains(err.Error(), "status 1") {
				t.Errorf("exit code lost: %q, %v", out, err)
			}
			// Also where the server shares the login between sessions: it is
			// closed again.
			if out, err := RunCapture(ctx, c, "sudo -n true"); err == nil {
				t.Errorf("sudo stays open for others: %q", out)
			}
			if asks, err := SudoAsks(ctx, c); !asks || err != nil {
				t.Error("an opened sudo counts as one that asks nothing", err)
			}
			// At once: neither closes sudo under the other.
			errs := make(chan error, 3)
			for range cap(errs) {
				go func() {
					out, err := try(ctx, c, "sudo true; sleep 0.3; sudo id -u", pw)
					if err == nil && out != "0\n" {
						err = errors.New(out)
					}
					errs <- err
				}()
			}
			for range cap(errs) {
				if err := <-errs; err != nil {
					t.Error("at once:", err)
				}
			}
			// Taken back while sudo asks (2) or opens (3): nothing runs.
			for last := 2; last <= 3; last++ {
				turns, given := 0, false
				gone := errors.New("gone")
				out, err := RunCaptureSudo(ctx, c, "echo ran", SudoUse{Password: pw, Login: user, Given: func() { given = true }, Turn: func() error {
					if turns++; turns >= last {
						return gone
					}
					return nil
				}})
				if !errors.Is(err, gone) || out != "" || given != (last == 3) {
					t.Errorf("taken back at %d: %q, %v, password given %v", last, out, err, given)
				}
			}
			// Long, and with all that a shell reads in its own way.
			long := strings.Repeat("0123456789abcdef", 6000)
			if out, err := try(ctx, c, "sudo cat /dev/null; echo '"+long+"' | wc -c", pw); err != nil || strings.TrimSpace(out) != "96001" {
				t.Errorf("long command: %.200q, %v", out, err)
			}
			// Cut off on the way: not a part of it runs.
			sess, err := c.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			defer context.AfterFunc(ctx, func() { sess.Close() })()
			sess.Stdin = strings.NewReader(pw + "\necho ran; echo r")
			cut, err := sess.CombinedOutput(sudoScript("n0"))
			if err == nil || !strings.Contains(string(cut), "n0-in") || !strings.Contains(string(cut), "did not arrive whole") || strings.Contains(string(cut), "ran\n") {
				t.Errorf("half a command: %q, %v", cut, err)
			}
			// The password is nowhere the command can look.
			out, _ := try(ctx, c, "sudo cat /proc/self/environ /proc/[0-9]*/cmdline 2>/dev/null | tr '\\0' ' '; cat", pw)
			if strings.Contains(out, pw) || out == "" {
				t.Errorf("the command sees the password, or nothing at all (%d bytes)", len(out))
			}
			if out, err := try(ctx, c, "echo ran", "wrong"); !errors.Is(err, ErrSudoRefused) || out != "" {
				t.Errorf("wrong password: %q, %v", out, err)
			}
			if out, _ := RunCapture(ctx, c, "sudo id"); !SudoNoTicket(out) {
				t.Errorf("without a password: %q", out)
			}
		})
	}
	if u := os.Getenv("SUDOTEST_NOPASSWD"); u != "" {
		t.Run("nopasswd", func(t *testing.T) {
			t.Parallel()
			c := dial(t, u)
			if asks, err := SudoAsks(ctx, c); asks || err != nil {
				t.Error("sudo asks", err)
			}
			// Not asked before the command, the password goes nowhere.
			out, err := try(ctx, c, "sudo id -u; cat", pw)
			if err != nil || out != "0\n" {
				t.Errorf("%q, %v", out, err)
			}
		})
	}
	if u := os.Getenv("SUDOTEST_NOSUDO"); u != "" {
		t.Run("nosudo", func(t *testing.T) {
			t.Parallel()
			out, err := try(ctx, dial(t, u), "echo ran", pw)
			if err == nil || out != "" {
				t.Errorf("%q, %v", out, err)
			}
			t.Log(err)
		})
	}
}
