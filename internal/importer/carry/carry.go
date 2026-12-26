// Package carry holds what the ssh_config and PuTTY importers share beyond a
// host's address: its port forwards, the jump hosts linked to connections of
// the same import, and the list of what did not come along.
package carry

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Forward is one parsed port forward, in the app's columns: Local is always
// the side that listens (on the server for a remote forward) and Remote where
// it leads (for a remote forward, a host seen from this machine).
type Forward struct {
	Kind       string // "local" | "remote" | "dynamic"
	LocalAddr  string
	LocalPort  uint16
	RemoteHost string
	RemotePort uint16
}

// Hop is one jump host. ID links it to a connection; without one it is
// spelled out.
type Hop struct {
	ID   string
	Name string // the linked connection's, for lists
	Host string
	User string
	Port uint16
}

// Same tells whether a connection that was there before the import can stand
// for an imported host of its name: the same address, and the user and port it
// ends up with, folders included, are the imported ones. Only an SSH
// connection can: a web page's hostname is its whole address.
func Same(db *store.DB, c *store.Connection, host, user string, port uint16) bool {
	if c.Protocol != "" && c.Protocol != "ssh" || !strings.EqualFold(c.Hostname, host) {
		return false
	}
	s, err := resolver.ResolveConnection(db, c.ID)
	if err != nil {
		return false
	}
	if user != "" {
		have := s.Username
		if have == nil && s.AuthRef != nil {
			if cred, err := db.GetCredential(*s.AuthRef); err == nil && cred != nil {
				have = cred.DefaultUsername
			}
		}
		if have == nil || *have != user {
			return false
		}
	}
	return s.Port == port || port == 0 && s.Port == 22
}

// Port is the port a connection ends up with, its folders included; 0 when it
// cannot be told.
func Port(db *store.DB, id string) uint16 {
	s, err := resolver.ResolveConnection(db, id)
	if err != nil {
		return 0
	}
	return s.Port
}

// Chain links hops, first dialled first.
func Chain(hops []Hop) *store.JumpHostOverride {
	var next *store.JumpHostSpec
	for i := len(hops) - 1; i >= 0; i-- {
		h := hops[i]
		spec := &store.JumpHostSpec{Hostname: h.Host, Via: next}
		if h.ID != "" {
			id := h.ID
			spec.ConnectionID = &id
		} else {
			if h.User != "" {
				u := h.User
				spec.Username = &u
			}
			if h.Port != 0 {
				p := h.Port
				spec.Port = &p
			}
		}
		next = spec
	}
	if next == nil {
		return nil
	}
	return &store.JumpHostOverride{Kind: "chain", Chain: next}
}

// SetRoute gives a connection this import created its jump hosts. When that
// fails, everything the import created goes again: without its way in a
// connection would be dialled directly, others may already jump through it,
// and the next import would skip them all as already there.
func SetRoute(db *store.DB, name, id string, o store.InheritableSettings, created []string) error {
	_, err := db.UpdateConnection(store.UpdateConnection{ID: id, Overrides: &o})
	if err == nil {
		return nil
	}
	left := 0
	for _, c := range created {
		if db.DeleteConnection(c) != nil {
			left++
		}
	}
	if left > 0 {
		return fmt.Errorf("saving the jump host of %s: %w; %d connections of this import could not be removed again, delete them before you repeat it", name, err, left)
	}
	return fmt.Errorf("saving the jump host of %s: %w; nothing was imported", name, err)
}

// CreateForwards adds the forwards to a connection. They start with the
// connection, as they did in the program they come from. It returns how many
// were created and what failed.
func CreateForwards(db *store.DB, connID string, fs []Forward) (n int, errs []string) {
	for _, f := range fs {
		in := store.NewPortForward{ConnectionID: connID, Kind: f.Kind, AutoStart: true}
		addr, port := f.LocalAddr, f.LocalPort
		in.LocalAddr, in.LocalPort = &addr, &port
		if f.Kind != "dynamic" {
			host, rport := f.RemoteHost, f.RemotePort
			in.RemoteHost, in.RemotePort = &host, &rport
		}
		if _, err := db.CreatePortForward(in); err != nil {
			errs = append(errs, fmt.Sprintf("port forward %s %d: %v", f.Kind, f.LocalPort, err))
			continue
		}
		n++
	}
	return n, errs
}

// Parse builds a forward from its listening side and, unless it is dynamic,
// the target it leads to.
func Parse(kind, listen, target string) (Forward, bool) {
	addr, port, ok := Listen(listen)
	if !ok {
		return Forward{}, false
	}
	if kind == "dynamic" {
		return Forward{Kind: kind, LocalAddr: addr, LocalPort: port}, true
	}
	host, tport, ok := Target(target)
	if !ok {
		return Forward{}, false
	}
	return Forward{Kind: kind, LocalAddr: addr, LocalPort: port, RemoteHost: host, RemotePort: tport}, true
}

// Listen reads the listening side of a forward, "[bind_address:]port" (also
// "bind_address/port"). No address means loopback, "*" every interface.
func Listen(s string) (addr string, port uint16, ok bool) {
	host, p := splitPort(s)
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", 0, false
	}
	switch host {
	case "", "localhost":
		host = "127.0.0.1"
	case "*":
		host = "0.0.0.0"
	}
	return host, uint16(n), true
}

// Target reads the side a forward leads to, "host:port" or "host/port".
func Target(s string) (host string, port uint16, ok bool) {
	h, p := splitPort(s)
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 || h == "" {
		return "", 0, false
	}
	return h, uint16(n), true
}

func splitPort(s string) (host, port string) {
	s = strings.TrimSpace(s)
	if h, p, err := net.SplitHostPort(s); err == nil {
		return h, p
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return strings.Trim(s[:i], "[]"), s[i+1:]
	}
	if strings.Contains(s, ":") {
		return "", "" // an address without a port
	}
	return "", s
}

// NotCarried is one setting that has no counterpart in the app, or was left
// out on purpose, and the connections that had it.
type NotCarried struct {
	What  string   `json:"what"`
	Hosts []string `json:"hosts"`
	// Minor: its absence does not change where or how a connection is made.
	Minor bool `json:"minor"`
}

// Left collects NotCarried in the order the settings were first met.
type Left struct {
	list []NotCarried
	at   map[string]int
}

// leftKey: the setting's name in any case is one, its value is not.
func leftKey(what string) string {
	name, value, _ := strings.Cut(what, " ")
	return strings.ToLower(name) + " " + value
}

// AddMinor is Add for a setting nobody will miss.
func (l *Left) AddMinor(what, host string) {
	l.Add(what, host)
	l.list[l.at[leftKey(what)]].Minor = true
}

// Add notes that host had what.
func (l *Left) Add(what, host string) {
	if l.at == nil {
		l.at = map[string]int{}
	}
	i, ok := l.at[leftKey(what)]
	if !ok {
		i = len(l.list)
		l.at[leftKey(what)] = i
		l.list = append(l.list, NotCarried{What: what, Hosts: []string{}})
	}
	for _, h := range l.list[i].Hosts {
		if h == host {
			return
		}
	}
	if host != "" {
		l.list[i].Hosts = append(l.list[i].Hosts, host)
	}
}

// List is never nil: the frontend reads its length.
func (l *Left) List() []NotCarried {
	if l.list == nil {
		return []NotCarried{}
	}
	return l.list
}
