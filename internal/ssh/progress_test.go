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
	report, stop := perFolder(func(p DirProgress) { got = append(got, p.FilesDone) })
	defer stop()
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

// What was held back is reported when the time is up: a large file after a
// small one is named while it is copied. Nothing comes after the end.
func TestProgressPerFolderCatchesUp(t *testing.T) {
	old := progressEvery
	progressEvery = 20 * time.Millisecond
	defer func() { progressEvery = old }()
	got := make(chan string, 10)
	report, stop := perFolder(func(p DirProgress) { got <- p.CurrentPath })
	report(DirProgress{FilesTotal: 3, CurrentPath: "small"})
	report(DirProgress{FilesTotal: 3, FilesDone: 1, CurrentPath: "large"})
	for _, want := range []string{"small", "large"} {
		select {
		case name := <-got:
			if name != want {
				t.Fatalf("reported %s, want %s", name, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was never reported", want)
		}
	}
	report(DirProgress{FilesTotal: 3, FilesDone: 2, CurrentPath: "last"})
	stop()
	before := len(got) // on a slow machine the last one was due already
	time.Sleep(60 * time.Millisecond)
	if len(got) != before {
		t.Fatal("reported after the end")
	}
}
