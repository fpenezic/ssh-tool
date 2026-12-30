package shellssh

import (
	"os"
	"path/filepath"
	"testing"

	"ssh-tool/internal/shellssh/client"
)

// A name left out in an earlier run of the app does not stay in the file.
func TestLeftOutOfAnEarlierRun(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, client.LeftOutFile)
	if err := os.WriteFile(left, []byte("old-db is kept out.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &files{dir: dir, last: map[string]string{}}
	if err := f.write(left, ""); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(left); err != nil || len(b) != 0 {
		t.Errorf("%q %v", b, err)
	}
}
