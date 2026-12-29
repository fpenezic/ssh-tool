package share

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type stuckSession struct {
	in, out chan struct{}
	once    sync.Once
}

func (s *stuckSession) Scrollback() ([]byte, uint64) { return nil, 0 }
func (s *stuckSession) Write([]byte) error {
	s.once.Do(func() { close(s.in) })
	<-s.out
	return nil
}

type countSession struct{ n atomic.Int32 }

func (s *countSession) Scrollback() ([]byte, uint64) { return nil, 0 }
func (s *countSession) Write([]byte) error           { s.n.Add(1); return nil }

// Stop and Kick cut every guest off at once, also while an earlier one does
// not answer the goodbye.
func TestEndingCutsEveryGuestOff(t *testing.T) {
	for _, kick := range []bool{false, true} {
		stuck := &stuckSession{in: make(chan struct{}), out: make(chan struct{})}
		typed := &countSession{}
		srv := NewServer(Config{Resolve: func(id string) (Sourced, bool) {
			if id == "stuck" {
				return stuck, true
			}
			return typed, true
		}})
		sh := newShareSession("sh1", "b", "host", LevelControl, true, 0, []byte(`{"tabs":[]}`),
			[]SharedSession{{Slot: "s1", RealID: "stuck"}, {Slot: "s2", RealID: "typed"}})
		srv.byID[sh.id], srv.byToken[sh.token], srv.cert = sh, sh, &Cert{}
		hs := httptest.NewServer(http.HandlerFunc(srv.handleGuest))
		url := "ws" + strings.TrimPrefix(hs.URL, "http") + "/s/" + sh.token + "/ws"
		join := func(n int) *websocket.Conn {
			c, _, err := websocket.Dial(context.Background(), url, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 500; i++ {
				srv.mu.Lock()
				k := len(srv.conns["sh1"])
				srv.mu.Unlock()
				if k == n {
					return c
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("the guest did not get in")
			return nil
		}
		send := func(c *websocket.Conn, f Frame) error {
			b, _ := json.Marshal(f)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			return c.Write(ctx, websocket.MessageText, b)
		}
		a, b := join(1), join(2)
		_ = send(a, Frame{T: TReady, Ready: &Ready{Sid: "s1"}})
		_ = send(a, Frame{T: TInput, Input: &Input{Sid: "s1", B64: "eA=="}})
		<-stuck.in
		_ = send(b, Frame{T: TReady, Ready: &Ready{Sid: "s2"}})
		_ = send(b, Frame{T: TInput, Input: &Input{Sid: "s2", B64: "eA=="}})
		for i := 0; i < 500 && typed.n.Load() == 0; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		if typed.n.Load() == 0 {
			t.Fatal("the guest cannot type at all")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if kick {
				srv.Kick("sh1", "127.0.0.1")
			} else {
				srv.Stop("sh1")
			}
		}()
		time.Sleep(100 * time.Millisecond)
		before := typed.n.Load()
		for i := 0; i < 20; i++ {
			if send(b, Frame{T: TInput, Input: &Input{Sid: "s2", B64: "eA=="}}) != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if n := typed.n.Load(); n != before {
			t.Errorf("kick %v: %d inputs after the end", kick, n-before)
		}
		close(stuck.out)
		<-done
		_ = a.CloseNow()
		_ = b.CloseNow()
		hs.Close()
	}
}
