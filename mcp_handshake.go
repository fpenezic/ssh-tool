//go:build !android && !ios

package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// How the bridge and the app make sure of each other before any MCP traffic.
// Both read the token from a file only this user can. The bridge does not send
// it: the address it dials may be left from an app that is gone, and somebody
// else can have the port by now. Each side proves that it knows the token:
//
//	bridge: SSHTOOLMCP2 <nonce>
//	app:    <nonce> <HMAC(token, "app" nonces)>
//	bridge: <HMAC(token, "bridge" nonces)>
//
// A bridge from before that sends the bare token, which the app still takes.
const mcpHello = "SSHTOOLMCP2"

func mcpProof(token, side, bridgeNonce, appNonce string) string {
	m := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(m, "%s %s %s", side, bridgeNonce, appNonce)
	return hex.EncodeToString(m.Sum(nil))
}

func mcpNonce() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// mcpGreetApp is the bridge's side. What the app sends after it is read from
// the returned reader.
func mcpGreetApp(c net.Conn, token string) (*bufio.Reader, error) {
	if token == "" {
		return nil, errors.New("no token")
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	defer c.SetDeadline(time.Time{})
	mine := mcpNonce()
	if _, err := io.WriteString(c, mcpHello+" "+mine+"\n"); err != nil {
		return nil, err
	}
	br := bufio.NewReader(c)
	line, err := mcpLine(br)
	if err != nil {
		return nil, errors.New("no answer from the app")
	}
	theirs, proof, _ := strings.Cut(line, " ")
	if subtle.ConstantTimeCompare([]byte(proof), []byte(mcpProof(token, "app", mine, theirs))) != 1 {
		return nil, errors.New("another program answers at the app's address")
	}
	_, err = io.WriteString(c, mcpProof(token, "bridge", mine, theirs)+"\n")
	return br, err
}

// mcpGreetBridge is the app's side. An empty token always fails, and a silent
// client does not hold the connection.
func mcpGreetBridge(c net.Conn, br *bufio.Reader, token string) bool {
	if token == "" {
		return false
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	defer c.SetDeadline(time.Time{})
	line, err := mcpLine(br)
	if err != nil {
		return false
	}
	theirs, ok := strings.CutPrefix(line, mcpHello+" ")
	if !ok {
		return subtle.ConstantTimeCompare([]byte(line), []byte(token)) == 1
	}
	mine := mcpNonce()
	if _, err := io.WriteString(c, mine+" "+mcpProof(token, "app", theirs, mine)+"\n"); err != nil {
		return false
	}
	if line, err = mcpLine(br); err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(line), []byte(mcpProof(token, "bridge", theirs, mine))) == 1
}

// mcpLine reads one short line; the other end is not trusted yet.
func mcpLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadSlice('\n') // at most the reader's buffer
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(line)), nil
}
