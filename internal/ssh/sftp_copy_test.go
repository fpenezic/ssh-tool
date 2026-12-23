package ssh

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func noProgress(DirProgress) {}

func TestSftpCopyFile(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir := t.TempDir()
	into := filepath.Join(dir, "into")
	if err := os.Mkdir(into, 0o755); err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "src"), filepath.Join(into, "src")
	want := writeRandom(t, src, 3<<20+123) // 0600
	var last DirProgress
	if _, err := SftpCopy(a, []string{src}, b, into, false, func(p DirProgress) { last = p }, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, want) {
		t.Fatal("the copy differs")
	}
	if last.BytesDone == 0 || last.BytesTotal != int64(len(want)) || last.FilesTotal != 0 {
		t.Errorf("progress %+v", last)
	}
	mode := func() os.FileMode { fi, _ := os.Stat(dst); return fi.Mode().Perm() }
	if mode() != 0o600 {
		t.Errorf("mode %o", mode())
	}
	// Replacing keeps who may read the file that was there; a read-only
	// source is no obstacle.
	if err := os.Chmod(dst, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SftpCopy(a, []string{src}, b, into, false, noProgress, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dst); fi.Size() != 0 || mode() != 0o444 {
		t.Errorf("replaced: %d bytes, mode %o", fi.Size(), mode())
	}
	if _, err := os.Stat(dst + PartSuffix); !os.IsNotExist(err) {
		t.Error("the .part stayed")
	}
}

func TestSftpCopyFolder(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	src, dst := filepath.Join(t.TempDir(), "conf"), filepath.Join(t.TempDir(), "current")
	if err := os.MkdirAll(filepath.Join(src, "sub", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	one := writeRandom(t, filepath.Join(src, "one"), 70000)
	two := writeRandom(t, filepath.Join(src, "sub", "run me.sh"), 10)
	_ = os.Chmod(filepath.Join(src, "sub", "run me.sh"), 0o755)
	if err := os.Symlink("one", filepath.Join(src, "link")); err != nil {
		t.Skip("no symlinks here")
	}
	// Reached through a link, as a "current" folder often is.
	via := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(src, via); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(t.TempDir(), "extra")
	writeRandom(t, extra, 5)
	var last DirProgress
	skipped, err := SftpCopy(a, []string{via, extra}, b, filepath.Dir(dst), false, func(p DirProgress) { last = p }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 1 || last.FilesDone != 3 || last.FilesTotal != 3 || last.BytesDone != 70015 {
		t.Errorf("skipped %d, progress %+v", skipped, last)
	}
	if fi, err := os.Stat(filepath.Join(filepath.Dir(dst), "extra")); err != nil || fi.Size() != 5 {
		t.Errorf("the second item: %v", err)
	}
	g1, _ := os.ReadFile(filepath.Join(dst, "one"))
	g2, _ := os.ReadFile(filepath.Join(dst, "sub", "run me.sh"))
	if !bytes.Equal(g1, one) || !bytes.Equal(g2, two) {
		t.Error("contents differ")
	}
	for p, want := range map[string]os.FileMode{"secret": 0o700, "sub/run me.sh": 0o755, "sub/empty": 0o755} {
		if fi, err := os.Stat(filepath.Join(dst, p)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
}

func TestSftpCopyRefusesItself(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir := t.TempDir()
	writeRandom(t, filepath.Join(dir, "f"), 10)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(filepath.Join(sub, "f"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"a file onto itself":   {filepath.Join(dir, "f"), dir},
		"a folder onto itself": {sub, dir},
		"a folder into itself": {dir, sub},
		"a file over a folder": {filepath.Join(dir, "f"), sub},
	} {
		if _, err := SftpCopy(a, []string{c[0]}, b, c[1], true, noProgress, nil); err == nil {
			t.Error(name)
		}
	}
	if left, _ := os.ReadDir(sub); len(left) != 1 {
		t.Errorf("something was written: %v", left)
	}
}

func TestSftpCopyResumesAndCancels(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir := t.TempDir()
	into := filepath.Join(dir, "into")
	if err := os.Mkdir(into, 0o755); err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "src"), filepath.Join(into, "src")
	want := writeRandom(t, src, 3<<20)
	half := len(want) / 2
	if err := os.WriteFile(dst+PartSuffix, want[:half], 0o600); err != nil {
		t.Fatal(err)
	}
	first := int64(-1)
	if _, err := SftpCopy(a, []string{src}, b, into, false, func(p DirProgress) {
		if first < 0 {
			first = p.BytesDone
		}
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, want) || first <= int64(half) {
		t.Errorf("resume: same %v, first progress %d", bytes.Equal(got, want), first)
	}
	cancel := make(chan struct{})
	close(cancel)
	_ = os.Remove(dst)
	if _, err := SftpCopy(a, []string{src}, b, into, false, noProgress, cancel); !errors.Is(err, ErrTransferCancelled) {
		t.Errorf("cancel: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("a cancelled copy left a file under the real name")
	}
}

// A source that breaks off half way must never pass for a complete file.
func TestSftpCopyFailsWhenTheSourceBreaksOff(t *testing.T) {
	c2sR, c2sW := latencyPipe(time.Millisecond)
	s2cR, s2cW := latencyPipe(time.Millisecond)
	srv, err := sftp.NewServer(struct {
		io.Reader
		io.WriteCloser
	}{c2sR, s2cW})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	cli, err := sftp.NewClientPipe(s2cR, c2sW)
	if err != nil {
		t.Fatal(err)
	}
	a, b := &Session{sftp: &sftpHolder{client: cli}}, sftpOverLatency(t, 0)
	dir := t.TempDir()
	into := filepath.Join(dir, "into")
	if err := os.Mkdir(into, 0o755); err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "src"), filepath.Join(into, "src")
	want := writeRandom(t, src, 16<<20)
	cut := false
	_, err = SftpCopy(a, []string{src}, b, into, false, func(p DirProgress) {
		if !cut {
			cut = true
			c2sR.Close()
			s2cR.Close()
		}
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "source") {
		t.Errorf("err = %v", err)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Error("a broken copy took the real name")
	}
	// What is left is a clean start of the file.
	part, _ := os.ReadFile(dst + PartSuffix)
	if !bytes.HasPrefix(want, part) {
		t.Error("the .part is not the beginning of the source")
	}
}
