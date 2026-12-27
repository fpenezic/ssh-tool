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
