//go:build !windows

package client

import (
	"net"
	"time"
)

// Dial opens the app's socket.
func Dial(addr string) (net.Conn, error) { return net.DialTimeout("unix", addr, 5*time.Second) }
