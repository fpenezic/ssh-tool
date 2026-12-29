//go:build !android && !ios

package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
)

// runMcpBridge is the `--mcp-bridge` entrypoint. It is a dumb bidirectional
// pipe: the LLM client speaks MCP (newline-delimited JSON-RPC) over this
// process's stdin/stdout, and we forward it verbatim to the running ssh-tool
// desktop app over its local socket, where the actual MCP server lives (see
// app_mcp_desktop.go). No MCP logic here - MCP-over-socket IS the protocol.
//
// Returns a process exit code. A non-zero code + a stderr line is what the LLM
// client surfaces when the app isn't running or the bridge is disabled.
func runMcpBridge() int {
	conn, err := dialMcp()
	if err != nil {
		fmt.Fprintf(os.Stderr,
			"ssh-tool mcp bridge: cannot reach the app (%v).\n"+
				"Make sure ssh-tool is running and 'Allow LLM (MCP) access' is enabled in Settings.\n",
			err)
		return 1
	}
	defer conn.Close()

	// Pump both directions; exit when either side closes.
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(conn, os.Stdin); done <- struct{}{} }()
	go func() { _, _ = io.Copy(os.Stdout, conn); done <- struct{}{} }()
	<-done
	return 0
}

// mcpBridgeConn is the app after the greeting: br may hold what it sent first.
type mcpBridgeConn struct {
	net.Conn
	br *bufio.Reader
}

func (c mcpBridgeConn) Read(p []byte) (int, error) { return c.br.Read(p) }

// dialMcp connects to the app and checks that it is the app (mcpGreetApp). It
// prefers the loopback TCP leg when the app has enabled it (mcp-bridge.tcp
// file present) - this is the path a WSL client uses to reach the Windows app,
// since WSL2 forwards localhost to the host but can't see the app's unix
// socket. Falls back to the local socket otherwise. The tokens are in files
// only this user can read.
func dialMcp() (net.Conn, error) {
	if b, err := os.ReadFile(mcpTCPPath()); err == nil {
		parts := strings.SplitN(strings.TrimSpace(string(b)), "\n", 2)
		if len(parts) == 2 {
			if c, derr := net.Dial("tcp", strings.TrimSpace(parts[0])); derr == nil {
				if br, gerr := mcpGreetApp(c, strings.TrimSpace(parts[1])); gerr == nil {
					return mcpBridgeConn{c, br}, nil
				}
				_ = c.Close()
			}
		}
	}
	conn, err := dialLocal(mcpSocketPath())
	if err != nil {
		return nil, err
	}
	token, err := os.ReadFile(mcpLocalTokenPath())
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read mcp token: %w", err)
	}
	br, err := mcpGreetApp(conn, strings.TrimSpace(string(token)))
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return mcpBridgeConn{conn, br}, nil
}
