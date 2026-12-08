package creds

import (
	"os"
	"time"
)

// replaceFile renames tmp over path, trying again for a short while when it
// fails. On Windows a rename over a file another process has open (an
// antivirus scan, the search indexer, a backup tool) fails with "Access is
// denied" or a sharing violation for a moment after a write; the vault
// itself never keeps the file open. A sync pull hit this and fell back to a
// restart. Elsewhere the first attempt succeeds and nothing changes.
func replaceFile(tmp, path string) error {
	delay := 25 * time.Millisecond
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		if _, statErr := os.Stat(tmp); statErr != nil {
			return err // nothing left to rename: not a transient lock
		}
		if attempt == 7 {
			break // no attempt left to wait for
		}
		time.Sleep(delay)
		delay *= 2 // 25 ms ... 1.6 s, about 3 s in all
	}
	return err
}
