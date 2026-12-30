package ssh

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// swapPart puts a link to victim in the place of the partial file, once there
// is one, as another account with a right to the directory could.
func swapPart(into, victim string, stop <-chan struct{}) <-chan bool {
	done := make(chan bool, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- false
				return
			case <-time.After(time.Millisecond):
			}
			if m, _ := filepath.Glob(filepath.Join(into, "*"+PartSuffix)); len(m) == 1 {
				_ = os.Remove(m[0])
				done <- os.Symlink(victim, m[0]) == nil
				return
			}
		}
	}()
	return done
}

func TestCopyLeavesLinkedFilesAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and permission bits")
	}
	setup := func(t *testing.T, srcMode os.FileMode) (src, into, victim string) {
		dir := t.TempDir()
		src, into, victim = filepath.Join(dir, "src"), filepath.Join(dir, "into"), filepath.Join(dir, "victim")
		writeRandom(t, src, 1000)
		if err := os.Chmod(src, srcMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(into, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	untouched := func(t *testing.T, victim string) {
		t.Helper()
		fi, err := os.Stat(victim)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(victim); string(b) != "untouched" || fi.Mode().Perm() != 0o600 {
			t.Errorf("the linked file has %d bytes and mode %o", len(b), fi.Mode().Perm())
		}
	}
	for _, mode := range []os.FileMode{0o755, 0o444} {
		src, into, victim := setup(t, mode)
		a, b := sftpOverLatency(t, 0), sftpOverLatency(t, 20*time.Millisecond)
		stop := make(chan struct{})
		swapped := swapPart(into, victim, stop)
		_, _ = SftpCopy(a, []string{src}, b, into, nil, "a", "b", noProgress, nil)
		close(stop)
		if !<-swapped {
			t.Fatal("the link did not get in, nothing was tested")
		}
		untouched(t, victim)
	}
	// A link that waits under the name.
	src, into, victim := setup(t, 0o644)
	fi, _ := os.Stat(src)
	dst := filepath.Join(into, "src")
	if err := os.Symlink(victim, (&copier{source: "a", server: "b"}).partName(src, fi, dst)); err != nil {
		t.Fatal(err)
	}
	if _, err := SftpCopy(sftpOverLatency(t, 0), []string{src}, sftpOverLatency(t, 0), into, nil, "a", "b", noProgress, nil); err != nil {
		t.Fatal(err)
	}
	untouched(t, victim)
	// The same for an upload.
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, dst+PartSuffix); err != nil {
		t.Fatal(err)
	}
	cli, err := sftpOverLatency(t, 0).SFTPClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uploadFile(cli, "s", src, dst, func(int64, int64) {}, nil); err != nil {
		t.Fatal(err)
	}
	untouched(t, victim)
	if got, err := os.Lstat(dst); err != nil || !got.Mode().IsRegular() || got.Size() != 1000 {
		t.Errorf("uploaded: %v %v", got, err)
	}
}

// The name of an upload's partial file may be somebody's own file.
func TestUploadLeavesOtherPartsAlone(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("permission bits")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	writeRandom(t, src, 100)
	cli, err := sftpOverLatency(t, 0).SFTPClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst+PartSuffix, []byte("mine"), 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := uploadFile(cli, "s", src, dst, func(int64, int64) {}, nil); err == nil {
		t.Error("a read-only file was no obstacle")
	}
	if b, _ := os.ReadFile(dst + PartSuffix); string(b) != "mine" {
		t.Errorf("the file is %q", b)
	}
	if err := os.Remove(dst + PartSuffix); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dst+PartSuffix, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := uploadFile(cli, "s", src, dst, func(int64, int64) {}, nil); err == nil {
		t.Error("a folder was no obstacle")
	}
	if fi, err := os.Stat(dst + PartSuffix); err != nil || !fi.IsDir() {
		t.Error("the folder is gone")
	}
}

func TestCopyNamesThatArePaths(t *testing.T) {
	c := &copier{}
	for _, x := range []struct {
		name, dir string
		ok        bool
	}{
		{`dev-disk\x2d1.device`, "/srv", true}, {`a..b\c`, "/srv", true}, {"a:b", "/srv", true}, {"x/y", "/C:/data", true},
		{`..\..\x`, "/srv", false}, {`a\..`, "/srv", false}, {`d/a\../x`, "/srv", false},
		{`a\b`, "/C:/data", false}, {"C:x", "/C:/data", false}, {`a\b`, "D:/data", false}, {"a:b", "/a:archive", true}, {"a:b", "/C:", false},
	} {
		if err := c.nameFits(x.name, x.dir); (err == nil) != x.ok {
			t.Errorf("%s into %s: %v", x.name, x.dir, err)
		}
	}
}
