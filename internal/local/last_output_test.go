//go:build !windows

package local

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a shell writes last reaches the sink before the close hook, which ends a
// recording, also when a program it left behind keeps the terminal open.
func TestCloseHookComesAfterTheLastOutput(t *testing.T) {
	for _, bg := range []string{"", "sleep 5 & "} {
		for range 2 {
			s, err := Spawn(SpawnRequest{Kind: "sh", InitialCommand: bg + `i=0; while [ $i -lt 3000 ]; do echo 0123456789; i=$((i+1)); done; printf 'the %s' end; exit`})
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var out strings.Builder
			s.SetOutputSink(func(b []byte, _ uint64) {
				time.Sleep(25 * time.Millisecond) // a busy window
				mu.Lock()
				out.Write(b)
				mu.Unlock()
			})
			got := make(chan string, 1)
			s.SetOnClose(func(string) {
				mu.Lock()
				got <- out.String()
				mu.Unlock()
			})
			s.Start()
			select {
			case o := <-got:
				if !strings.Contains(o, "the end") {
					t.Fatalf("background %q: the last of %d bytes is missing", bg, len(o))
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the shell did not end")
			}
		}
	}
}

// tailPty has one more thing to say when it is closed.
type tailPty struct {
	overlapPty
	closed chan struct{}
	step   int
}

func (p *tailPty) Close() error { close(p.closed); return nil }

func (p *tailPty) Read(b []byte) (int, error) {
	p.step++
	switch p.step {
	case 1:
		return copy(b, "first "), nil
	case 2:
		<-p.closed
		time.Sleep(20 * time.Millisecond)
		return copy(b, "last"), nil
	}
	return 0, io.EOF
}

func TestCloseHookWaitsForThePump(t *testing.T) {
	s := &Session{ID: "t", pty: &tailPty{closed: make(chan struct{})}, done: make(chan struct{}), pumped: make(chan struct{})}
	go func() { defer close(s.pumped); s.pumpOutput() }()
	var got string
	s.SetOnClose(func(string) { b, _ := s.Scrollback(); got = string(b) })
	s.Disconnect()
	if got != "first last" {
		t.Errorf("the hook ran after %q", got)
	}
}
