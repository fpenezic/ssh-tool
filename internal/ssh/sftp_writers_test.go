package ssh

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// Two transfers into one file, whatever they are: the second is refused, the
// first one's file is whole, and the place is free again afterwards.
func TestTransfersRefuseASecondWriter(t *testing.T) {
	a, b := sftpOverLatency(t, time.Millisecond), sftpOverLatency(t, 0)
	dir := t.TempDir()
	want := writeRandom(t, filepath.Join(dir, "one"), 4<<20)
	writeRandom(t, filepath.Join(dir, "two"), 1<<20)
	link := filepath.Join(dir, "link")
	linked := os.Symlink(dir, link)
	one, two, dst := filepath.Join(dir, "one"), filepath.Join(dir, "two"), filepath.Join(dir, "dst")
	up := func(s *Session, src, dst string, p func(int64, int64)) error {
		_, err := s.SftpUpload("srv", src, dst, p, nil)
		return err
	}
	down := func(s *Session, src, dst string, p func(int64, int64)) error {
		_, err := s.SftpDownload(src, dst, p, nil)
		return err
	}
	into := t.TempDir()
	copyTo := func(s *Session, src, _ string, _ func(int64, int64)) error {
		_, err := SftpCopy(s, []string{src}, s, into, replaceAll, "x", "srv", noProgress, nil)
		return err
	}
	for _, c := range []struct {
		name          string
		first, second func(*Session, string, string, func(int64, int64)) error
		dst, dst2     string
	}{
		{"two uploads", up, up, dst, dir + "//dst"},
		{"two downloads", down, down, dst, filepath.Join(link, "dst")},
		{"a download into the other's partial file", down, down, dst, dst + PartSuffix},
		{"an upload into the other's partial file", up, up, dst, dst + PartSuffix},
		{"upload and copy", up, copyTo, filepath.Join(into, "two"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if linked != nil && strings.HasPrefix(c.dst2, link) {
				t.Skip(linked)
			}
			var once sync.Once
			var second error
			if err := c.first(a, one, c.dst, func(int64, int64) {
				once.Do(func() { second = c.second(b, two, c.dst2, func(int64, int64) {}) })
			}); err != nil {
				t.Fatal(err)
			}
			if second == nil || !strings.Contains(second.Error(), "another transfer") {
				t.Errorf("the second one: %v", second)
			}
			if got, _ := os.ReadFile(c.dst); !bytes.Equal(got, want) {
				t.Error("the first one's file is damaged")
			}
			if err := c.first(a, one, c.dst, func(int64, int64) {}); err != nil {
				t.Errorf("the place is still taken: %v", err)
			}
		})
	}
}

// Another server's file of the same name is another file.
func TestTransfersToTwoServersDoNotBlockEachOther(t *testing.T) {
	cli := sftpOverLatency(t, 0).sftp.client
	if remoteFile(cli, "a", "/f") == remoteFile(cli, "b", "/f") || localFile("/f") == remoteFile(cli, "a", "/f") {
		t.Error("two files under one name")
	}
}

// A file cut while it is transferred ends early without an error; that must not
// replace the destination.
func TestTransfersNoticeAShorterSource(t *testing.T) {
	for _, name := range []string{"upload", "download"} {
		t.Run(name, func(t *testing.T) {
			s := sftpOverLatency(t, 5*time.Millisecond)
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			writeRandom(t, src, 16<<20)
			old := writeRandom(t, dst, 100)
			cut := sync.OnceFunc(func() { _ = os.Truncate(src, 1000) })
			var err error
			if name == "upload" {
				_, err = s.SftpUpload("s", src, dst, func(int64, int64) { cut() }, nil)
			} else {
				_, err = s.SftpDownload(src, dst, func(int64, int64) { cut() }, nil)
			}
			if err == nil || !strings.Contains(err.Error(), "shorter") {
				t.Errorf("%v", err)
			}
			if got, _ := os.ReadFile(dst); !bytes.Equal(got, old) {
				t.Error("a part of the file replaced the whole one")
			}
		})
	}
}

// Files under /sys say a page and hold a line.
func TestTransfersTakeFilesShorterThanTheySay(t *testing.T) {
	src := "/sys/class/net/lo/address"
	fi, err := os.Stat(src)
	want, rerr := os.ReadFile(src)
	if runtime.GOOS != "linux" || err != nil || rerr != nil || int64(len(want)) >= fi.Size() {
		t.Skip("no such file here")
	}
	s := sftpOverLatency(t, 0)
	dir := t.TempDir()
	if _, err := s.SftpDownload(src, filepath.Join(dir, "down"), func(int64, int64) {}, nil); err != nil {
		t.Error("download:", err)
	}
	if _, err := s.SftpUpload("s", src, filepath.Join(dir, "up"), func(int64, int64) {}, nil); err != nil {
		t.Error("upload:", err)
	}
	for _, n := range []string{"down", "up"} {
		if got, _ := os.ReadFile(filepath.Join(dir, n)); !bytes.Equal(got, want) {
			t.Errorf("%s: %q", n, got)
		}
	}
}

// Through a linked folder it is the same file. With OpenSSH's own server: the one
// the other tests use does not resolve links.
func TestUploadThroughALinkedFolder(t *testing.T) {
	bin := "/usr/lib/openssh/sftp-server"
	if _, err := os.Stat(bin); err != nil {
		t.Skip(err)
	}
	open := func() *sftp.Client {
		cmd := exec.Command(bin)
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cli, err := sftp.NewClientPipe(out, in)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cli.Close(); _ = cmd.Wait() })
		return cli
	}
	a, b := open(), open()
	dir := t.TempDir()
	src, link := filepath.Join(dir, "src"), filepath.Join(t.TempDir(), "link")
	writeRandom(t, src, 4<<20)
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	var once sync.Once
	var second error
	if _, err := uploadFile(a, "srv", src, filepath.Join(dir, "dst"), func(int64, int64) {
		once.Do(func() { _, second = uploadFile(b, "srv", src, filepath.Join(link, "dst"), func(int64, int64) {}, nil) })
	}, nil); err != nil {
		t.Fatal(err)
	}
	if second == nil || !strings.Contains(second.Error(), "another transfer") {
		t.Errorf("through the link: %v", second)
	}
	if x, y := remoteFile(a, "srv", filepath.Join(dir, "x")), remoteFile(b, "srv", filepath.Join(link, "x")); x != y {
		t.Errorf("one file under two names: %q %q", x, y)
	}
}
