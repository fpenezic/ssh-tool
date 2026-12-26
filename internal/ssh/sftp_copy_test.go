package ssh

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func noProgress(DirProgress) {}

// What these tests find at the target may be replaced.
var replaceAll = []string{"src", "f", "sub", "d", "x", "x.part", "current", "extra"}

// partOf is the partial name a copy of src from server "a" uses.
func partOf(t *testing.T, src, dst string) string {
	t.Helper()
	fi, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	return (&copier{source: "a", server: "b"}).partName(src, fi, dst)
}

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
	if _, err := SftpCopy(a, []string{src}, b, into, replaceAll, "a", "b", func(p DirProgress) { last = p }, nil); err != nil {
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
	if _, err := SftpCopy(a, []string{src}, b, into, replaceAll, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dst); fi.Size() != 0 || mode() != 0o444 {
		t.Errorf("replaced: %d bytes, mode %o", fi.Size(), mode())
	}
	if _, err := os.Stat(partOf(t, src, dst)); !os.IsNotExist(err) {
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
	res, err := SftpCopy(a, []string{via, extra}, b, filepath.Dir(dst), replaceAll, "a", "b", func(p DirProgress) { last = p }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || len(res.Notes()) != 1 || last.FilesDone != 3 || last.FilesTotal != 3 || last.BytesDone != 70015 {
		t.Errorf("%+v, progress %+v", res, last)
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
		if _, err := SftpCopy(a, []string{c[0]}, b, c[1], replaceAll, "a", "a", noProgress, nil); err == nil {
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
	if err := os.WriteFile(partOf(t, src, dst), want[:half], 0o600); err != nil {
		t.Fatal(err)
	}
	first := int64(-1)
	if _, err := SftpCopy(a, []string{src}, b, into, replaceAll, "a", "b", func(p DirProgress) {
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
	if _, err := SftpCopy(a, []string{src}, b, into, replaceAll, "a", "b", noProgress, cancel); !errors.Is(err, ErrTransferCancelled) {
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
	_, err = SftpCopy(a, []string{src}, b, into, replaceAll, "a", "b", func(p DirProgress) {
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
	part, _ := os.ReadFile(partOf(t, src, dst))
	if !bytes.HasPrefix(want, part) {
		t.Error("the .part is not the beginning of the source")
	}
}

// A real "x.part" is no beginning of "x", copied along or there already.
func TestSftpCopyKeepsARealPartFile(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	x := writeRandom(t, filepath.Join(dir, "x"), 1000)
	p := writeRandom(t, filepath.Join(dir, "x.part"), 10)
	if _, err := SftpCopy(a, []string{filepath.Join(dir, "x.part"), filepath.Join(dir, "x")}, b, into, replaceAll, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	gx, _ := os.ReadFile(filepath.Join(into, "x"))
	gp, _ := os.ReadFile(filepath.Join(into, "x.part"))
	if !bytes.Equal(gx, x) || !bytes.Equal(gp, p) {
		t.Errorf("x %d bytes, x.part %d bytes", len(gx), len(gp))
	}
}

func TestSftpCopyRefusesASecondWriter(t *testing.T) {
	a, b, b2 := sftpOverLatency(t, 0), sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	want := writeRandom(t, filepath.Join(dir, "f"), 2<<20)
	src := []string{filepath.Join(dir, "f")}
	tried := false
	var second error
	if _, err := SftpCopy(a, src, b, into, replaceAll, "a", "b", func(DirProgress) {
		if !tried {
			tried = true
			_, second = SftpCopy(b2, src, b2, into, replaceAll, "c", "b", noProgress, nil)
		}
	}, nil); err != nil {
		t.Fatal(err)
	}
	if second == nil {
		t.Error("two copies wrote one file")
	}
	if got, _ := os.ReadFile(filepath.Join(into, "f")); !bytes.Equal(got, want) {
		t.Error("the first copy is damaged")
	}
	if _, err := SftpCopy(a, src, b, into, replaceAll, "a", "b", noProgress, nil); err != nil {
		t.Errorf("the place is still taken: %v", err)
	}
}

func TestSftpCopyKeepsSetgidOfTheParent(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(into, 0o755|os.ModeSetgid); err != nil {
		t.Skip("no setgid here")
	}
	probe := filepath.Join(into, "probe")
	_ = os.Mkdir(probe, 0o755)
	if fi, err := os.Stat(probe); err != nil || fi.Mode()&os.ModeSetgid == 0 {
		t.Skip("this file system does not pass setgid on")
	}
	if _, err := SftpCopy(a, []string{filepath.Join(dir, "d")}, b, into, replaceAll, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(into, "d")); fi.Mode()&os.ModeSetgid == 0 || fi.Mode().Perm() != 0o750 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestSftpCopyLeavesForeignFilesAlone(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	x := writeRandom(t, filepath.Join(dir, "x"), 1)
	p := writeRandom(t, filepath.Join(into, "x.part"), 10)
	src := []string{filepath.Join(dir, "x")}
	if _, err := SftpCopy(a, src, b, into, nil, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	gx, _ := os.ReadFile(filepath.Join(into, "x"))
	gp, _ := os.ReadFile(filepath.Join(into, "x.part"))
	if !bytes.Equal(gx, x) || !bytes.Equal(gp, p) {
		t.Errorf("x %d bytes, the x.part that was there %d", len(gx), len(gp))
	}
	// Now x is there, and nobody agreed to replace it.
	if _, err := SftpCopy(a, src, b, into, []string{"y"}, "a", "b", noProgress, nil); err == nil || !strings.Contains(err.Error(), "nothing was copied") {
		t.Errorf("replaced without a word: %v", err)
	}
}

func TestSftpCopyKeepsAReadOnlyFolder(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	inner := filepath.Join(dir, "ro", "in")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRandom(t, filepath.Join(inner, "f"), 10)
	for _, p := range []string{inner, filepath.Join(dir, "ro")} {
		if err := os.Chmod(p, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, p := range []string{filepath.Join(dir, "ro"), inner, filepath.Join(into, "ro"), filepath.Join(into, "ro", "in")} {
			_ = os.Chmod(p, 0o755)
		}
	})
	if _, err := SftpCopy(a, []string{filepath.Join(dir, "ro")}, b, into, nil, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	closed := func(when string) {
		t.Helper()
		for _, p := range []string{"ro", "ro/in"} {
			if fi, err := os.Stat(filepath.Join(into, p)); err != nil || fi.Mode().Perm() != 0o555 {
				t.Errorf("%s: %s: %v %v", when, p, fi, err)
			}
		}
	}
	closed("new")
	src := []string{filepath.Join(dir, "ro")}
	// One that was there keeps its permissions, whatever that means for the copy.
	_, _ = SftpCopy(a, src, b, into, []string{"ro"}, "a", "b", noProgress, nil)
	closed("again")
	// Broken off: a new one stays open for the next try, and that is said.
	other := t.TempDir()
	stop := make(chan struct{})
	once := sync.OnceFunc(func() { close(stop) })
	res, err := SftpCopy(a, src, b, other, nil, "a", "b", func(DirProgress) { once() }, stop)
	if !errors.Is(err, ErrTransferCancelled) || res.LostMode != 2 {
		t.Errorf("cancelled: %+v %v", res, err)
	}
	if _, err := SftpCopy(a, src, b, other, []string{"ro"}, "a", "b", noProgress, nil); err != nil {
		t.Errorf("next try: %v", err)
	}
}

func TestSftpCopyDoesNotReplaceWhatAppeared(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	writeRandom(t, filepath.Join(dir, "f"), 2<<20)
	theirs := filepath.Join(into, "f")
	_, err := SftpCopy(a, []string{filepath.Join(dir, "f")}, b, into, nil, "a", "b", func(DirProgress) { _ = os.WriteFile(theirs, []byte("theirs"), 0o600) }, nil)
	if got, _ := os.ReadFile(theirs); err == nil || string(got) != "theirs" {
		t.Errorf("replaced: %q %v", got, err)
	}
}

// The same for one that appeared before its turn in a copy of several items,
// and a read-only file can be tried again afterwards.
func TestSftpCopyDoesNotReplaceWhatAppearedBeforeItsTurn(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	srcs := []string{filepath.Join(dir, "big"), filepath.Join(dir, "conf")}
	writeRandom(t, srcs[0], 1<<20)
	want := writeRandom(t, srcs[1], 2<<20)
	theirs := filepath.Join(into, "conf")
	put := func(DirProgress) { _ = os.WriteFile(theirs, []byte("theirs"), 0o600) }
	_, err := SftpCopy(a, srcs, b, into, nil, "a", "b", put, nil)
	if got, _ := os.ReadFile(theirs); err == nil || string(got) != "theirs" {
		t.Errorf("replaced: %q %v", got, err)
	}
	_ = os.Remove(theirs)
	if err := os.Chmod(srcs[1], 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := SftpCopy(a, srcs[1:], b, into, nil, "a", "b", put, nil); err == nil {
		t.Error("a read-only one replaced it")
	}
	if _, err := SftpCopy(a, srcs[1:], b, into, []string{"conf"}, "a", "b", noProgress, nil); err != nil {
		t.Errorf("again: %v", err)
	}
	if got, _ := os.ReadFile(theirs); !bytes.Equal(got, want) {
		t.Error("the agreed copy did not arrive")
	}
}

func TestShortName(t *testing.T) {
	long := strings.Repeat("a", 199) + "\u010d" + strings.Repeat("b", 50)
	if got := shortName("/d/" + long); got != "/d/"+strings.Repeat("a", 199) {
		t.Errorf("%q", got)
	}
	if got := shortName("/d/x"); got != "/d/x" {
		t.Errorf("%q", got)
	}
}

// "A" and "a" in one copy are two files where case counts, new or merged into.
// The refusal needs a server that ignores case: only its rule is tested here.
func TestSftpCopyNamesThatDifferInCase(t *testing.T) {
	a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	for _, p := range []string{"d/A", "d/a", "d/Sub", "d/sub"} {
		if strings.HasSuffix(strings.ToLower(p), "sub") {
			_ = os.MkdirAll(filepath.Join(dir, p), 0o755)
			writeRandom(t, filepath.Join(dir, p, "f"), 10)
			continue
		}
		_ = os.MkdirAll(filepath.Join(dir, "d"), 0o755)
		writeRandom(t, filepath.Join(dir, p), 10)
	}
	for range 2 { // new, then merged into
		if _, err := SftpCopy(a, []string{filepath.Join(dir, "d")}, b, into, []string{"d"}, "a", "b", noProgress, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"A", "a", "Sub/f", "sub/f"} {
		want, _ := os.ReadFile(filepath.Join(dir, "d", p))
		if got, err := os.ReadFile(filepath.Join(into, "d", p)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if !bothListed([]string{"x", "A", "a"}, "A", "a") || bothListed([]string{"A"}, "A", "a") || bothListed([]string{"a"}, "A", "a") {
		t.Error("one file is not told from two")
	}
}

func TestSftpCopyNoticesAShorterSource(t *testing.T) {
	a, b := sftpOverLatency(t, 5*time.Millisecond), sftpOverLatency(t, 0)
	dir, into := t.TempDir(), t.TempDir()
	src := filepath.Join(dir, "f")
	writeRandom(t, src, 16<<20)
	cut := sync.OnceFunc(func() { _ = os.Truncate(src, 1000) })
	_, err := SftpCopy(a, []string{src}, b, into, nil, "a", "b", func(DirProgress) { cut() }, nil)
	if err == nil || !strings.Contains(err.Error(), "shorter") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(into, "f")); err == nil {
		t.Error("a part of the file passes for all of it")
	}
}
