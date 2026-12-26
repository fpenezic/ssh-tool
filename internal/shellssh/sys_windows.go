package shellssh

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var (
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procInJob        = kernel32.NewProc("IsProcessInJob")
	procPipeClientID = kernel32.NewProc("GetNamedPipeClientProcessId")
)

// listen opens a named pipe that only this user may open.
func listen(string) (net.Listener, string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, "", err
	}
	name := `\\.\pipe\ssh-tool-shell-` + hex.EncodeToString(b)
	ln, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + u.User.Sid.String() + ")"})
	return ln, name, err
}

func peerPID(c net.Conn) (int, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("not a pipe")
	}
	var pid uint32
	if r, _, err := procPipeClientID.Call(f.Fd(), uintptr(unsafe.Pointer(&pid))); r == 0 {
		return 0, err
	}
	return int(pid), nil
}

// group is a job object: everything the shell starts is in it, also when what
// started it has ended (which the ssh of Git for Windows always does).
type group struct{ job windows.Handle }

func newGroup(pid int) (*group, error) {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(p)
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(j, p); err != nil {
		_ = windows.CloseHandle(j)
		return nil, err
	}
	return &group{j}, nil
}

func (g *group) has(pid int) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(p)
	var in int32
	r, _, _ := procInJob.Call(uintptr(p), uintptr(g.job), uintptr(unsafe.Pointer(&in)))
	return r != 0 && in != 0
}

func (g *group) close() { _ = windows.CloseHandle(g.job) }

// descends is for Unix: the job object knows every program here.
func descends(int, int) bool { return false }
