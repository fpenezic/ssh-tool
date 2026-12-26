//go:build !android && !ios

package main

import (
	"context"
	"log"
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// notifyService starts the notifications without letting them stop the app:
// Wails ends it when a service fails to start, and on Linux this one does
// without a D-Bus session bus (a minimal desktop, a container).
type notifyService struct{}

// notifyReady: the notifications run. Sending before that uses a connection
// that is not there.
var notifyReady atomic.Bool

func (notifyService) ServiceName() string { return notifier.ServiceName() }

func (notifyService) ServiceStartup(ctx context.Context, o application.ServiceOptions) error {
	if err := notifier.ServiceStartup(ctx, o); err != nil {
		log.Printf("notifications: off, %v", err)
		if runtime.GOOS == "linux" {
			_ = notifier.ServiceShutdown() // it may have got its connection and failed later
		}
		return nil
	}
	notifyReady.Store(true)
	return nil
}

func (notifyService) ServiceShutdown() error {
	if !notifyReady.Swap(false) {
		return nil
	}
	return notifier.ServiceShutdown()
}
