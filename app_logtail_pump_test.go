package main

import (
	"testing"
	"time"
)

func TestLogTailRest(t *testing.T) {
	for n, ticks := range map[int]int{0: 1, 1: 1, 400: 1, 401: 2, 5000: 13} {
		if got := logTailRest(n); got != logTailTick*time.Duration(ticks) {
			t.Errorf("rest after %d lines: %v", n, got)
		}
	}
}
