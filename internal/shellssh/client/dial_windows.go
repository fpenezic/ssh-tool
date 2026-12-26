package client

import (
	"net"
	"time"

	"github.com/Microsoft/go-winio"
)

// Dial opens the app's named pipe.
func Dial(addr string) (net.Conn, error) {
	d := 5 * time.Second
	return winio.DialPipe(addr, &d)
}
