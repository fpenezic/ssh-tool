//go:build !windows

package shellssh

import (
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// listen opens a socket that only this user may open.
func listen(dir string) (net.Listener, string, error) {
	p := filepath.Join(dir, "sock")
	if len(p) > 100 { // macOS takes 104 bytes
		d, err := os.MkdirTemp("", "ssh-tool-")
		if err != nil {
			return nil, "", err
		}
		p = filepath.Join(d, "sock")
	}
	_ = os.Remove(p) // of an app that did not end well
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, "", err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	return ln, p, nil
}

func peerPID(c net.Conn) (int, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0, unix.ENOTSOCK
	}
	rc, err := u.SyscallConn()
	if err != nil {
		return 0, err
	}
	pid := 0
	if cerr := rc.Control(func(fd uintptr) { pid, err = peerOf(int(fd)) }); cerr != nil {
		return 0, cerr
	}
	return pid, err
}

// group is the shell's session: it leads one, and a program stays in it when
// what started it has ended.
type group struct{ sid int }

func newGroup(pid int) (*group, error) {
	sid, err := unix.Getsid(pid)
	if err != nil {
		return nil, err
	}
	if sid != pid { // not a session of its own: only its descendants then
		sid = -1
	}
	return &group{sid}, nil
}

func (g *group) has(pid int) bool {
	sid, err := unix.Getsid(pid)
	return err == nil && pid > 0 && sid == g.sid
}

func (g *group) close() {}

// descends follows the parents: a program may have started a session of its
// own (setsid, script).
func descends(pid, shell int) bool {
	for i := 0; i < 64 && pid > 1; i++ {
		if pid == shell {
			return true
		}
		pid = parentOf(pid)
	}
	return false
}
