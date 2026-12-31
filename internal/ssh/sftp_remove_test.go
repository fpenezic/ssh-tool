package ssh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A link goes itself, what it leads to stays; a folder with something in it says so.
func TestSftpRemove(t *testing.T) {
	s := sftpOverLatency(t, 0)
	dir := t.TempDir()
	full, link := filepath.Join(dir, "full"), filepath.Join(dir, "link")
	if err := os.Mkdir(full, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRandom(t, filepath.Join(full, "f"), 10)
	if err := s.SftpRemove(full); err == nil || !strings.Contains(err.Error(), "full is not empty") {
		t.Errorf("%v", err)
	}
	if err := os.Symlink(full, link); err != nil {
		t.Skip(err)
	}
	if err := s.SftpRemove(link); err != nil {
		t.Errorf("the link: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Error("the link is still there")
	}
	if err := s.SftpRemove(filepath.Join(full, "f")); err != nil {
		t.Errorf("what it led to: %v", err)
	}
	if err := s.SftpRemove(full); err != nil {
		t.Errorf("empty by now: %v", err)
	}
}
