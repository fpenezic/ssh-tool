package ssh

import (
	"testing"
	"time"
)

// However fast the chunks come, the window hears of them ten times a second,
// of the first and of the last.
func TestProgressByTime(t *testing.T) {
	old := progressEvery
	progressEvery = time.Hour
	defer func() { progressEvery = old }()
	var got []int64
	p := newProgress(100<<20, func(n, _ int64) { got = append(got, n) })
	for range 3200 {
		p.add(32 << 10)
	}
	if len(got) != 2 || got[0] != 32<<10 || got[1] != 100<<20 {
		t.Fatalf("progress at %v", got)
	}
}

// A folder of small files reports by time too, and its end always.
func TestProgressPerFolder(t *testing.T) {
	old := progressEvery
	progressEvery = time.Hour
	defer func() { progressEvery = old }()
	var got []int
	report := perFolder(func(p DirProgress) { got = append(got, p.FilesDone) })
	const files = 5000
	for i := range files {
		report(DirProgress{FilesDone: i, FilesTotal: files})
		report(DirProgress{FilesDone: i, FilesTotal: files, BytesDone: 1})
	}
	report(DirProgress{FilesDone: files, FilesTotal: files})
	if len(got) != 2 || got[0] != 0 || got[1] != files {
		t.Fatalf("reported at %v", got)
	}
}
