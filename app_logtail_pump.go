package main

import (
	"sync"
	"time"

	sshlayer "ssh-tool/internal/ssh"
)

const (
	logTailTick     = 120 * time.Millisecond
	logTailPerFlush = 400 // lines a window takes per tick in the long run
)

// logTailPump sends a tail's lines to its window in batches. A batch is
// whatever came since the last one, so nothing the handle still holds is
// left out; after a big one the pump rests in proportion, which keeps a
// flood from burying the window.
type logTailPump struct {
	emit func(LogTailLineBatch)
	mu   sync.Mutex
	h    *sshlayer.LogTailHandle
	sent int64
}

func newLogTailPump(emit func(LogTailLineBatch)) *logTailPump { return &logTailPump{emit: emit} }

// flush sends what is new and returns how many lines that was.
func (p *logTailPump) flush() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.h == nil {
		return 0 // over before run; the window reads the snapshot
	}
	lines, total := p.h.Since(p.sent)
	if len(lines) == 0 {
		return 0
	}
	p.sent = total
	p.emit(LogTailLineBatch{Lines: lines, Total: total})
	return len(lines)
}

// logTailRest is how long to wait after a batch of n lines.
func logTailRest(n int) time.Duration {
	return logTailTick * time.Duration(max(1, (n+logTailPerFlush-1)/logTailPerFlush))
}

func (p *logTailPump) run(h *sshlayer.LogTailHandle) {
	p.mu.Lock()
	p.h = h
	p.mu.Unlock()
	t := time.NewTimer(logTailTick)
	defer t.Stop()
	for {
		select {
		case <-h.Done():
			p.flush()
			return
		case <-t.C:
			t.Reset(logTailRest(p.flush()))
		}
	}
}
