package ssh

import (
	"testing"
	"time"
)

func TestCleanExit(t *testing.T) {
	for _, c := range []struct {
		code int
		ran  time.Duration
		want bool
	}{
		{0, time.Second, true},
		{130, time.Second, true},
		{143, time.Second, true},
		{1, time.Second, false}, // a forced command failing at once
		{7, time.Minute, true},  // logout after a failed curl
		{255, 30 * time.Second, true},
		{1, cleanExitAfter - time.Millisecond, false},
	} {
		if got := cleanExit(c.code, c.ran); got != c.want {
			t.Errorf("cleanExit(%d, %v) = %v, want %v", c.code, c.ran, got, c.want)
		}
	}
}
