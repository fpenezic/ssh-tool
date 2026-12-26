// Package puttyreg imports PuTTY sessions from a Windows registry
// export (.reg). PuTTY has no export UI of its own; the standard
// migration path is:
//
//	reg export HKCU\Software\SimonTatham\PuTTY\Sessions putty.reg
//
// Each [...\Sessions\<name>] section is one session; the name is
// PuTTY-%XX-encoded (space = %20). Only Protocol=ssh sessions are
// imported. KiTTY exports (9bis.com\KiTTY\Sessions) use the same
// layout and parse identically. PuTTY never stores passwords, so
// there are none to carry; an SSH proxy becomes a jump host, the
// tunnels port forwards, and what has no counterpart is listed.
//
// reg.exe writes .reg files as UTF-16LE; the frontend's FileReader
// decodes that via the BOM before the text reaches us, but Decode()
// also handles raw UTF-16 bytes for safety.
package puttyreg

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"ssh-tool/internal/importer/carry"
	"ssh-tool/internal/store"
)

// Entry is one parsed SSH session.
type Entry struct {
	Name string
	Host string
	Port uint16
	User string

	// Proxy is the SSH proxy (jump host); its Host may name another session.
	Proxy    *carry.Hop
	Forwards []carry.Forward
	KeyFile  string
	// Left names the settings that do not come along ("proxy (SOCKS 5)").
	Left []string
}

// Summary mirrors the other importers' shape.
type Summary struct {
	ConnectionsCreated int      `json:"connections_created"`
	ConnectionsSkipped int      `json:"connections_skipped"`
	SkippedNonSSH      int      `json:"skipped_non_ssh"`
	JumpLinked         int      `json:"jump_linked"`
	ForwardsCreated    int      `json:"forwards_created"`
	KeyFilesNoted      int      `json:"key_files_noted"`
	Warnings           []string `json:"warnings"`

	NotCarried []carry.NotCarried `json:"not_carried"`
	FromFolder []carry.NotCarried `json:"from_folder"` // left out, the folder gives the same
	OwnValues  []carry.NotCarried `json:"own_values"`  // set on the connection, the folder gives none or another
}

// Decode normalises raw .reg bytes to text: UTF-16LE/BE (reg.exe
// default, BOM-detected) or UTF-8 (with or without BOM).
func Decode(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16(raw[2:], false)
	}
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		return decodeUTF16(raw[2:], true)
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		return string(raw[3:])
	}
	return string(raw)
}

func decodeUTF16(b []byte, bigEndian bool) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if bigEndian {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
	}
	return string(utf16.Decode(u))
}

// unescapeName reverses PuTTY's %XX session-name encoding.
func unescapeName(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unquoteValue strips the quotes of a .reg string value and undoes
// its escaping (\\ and \").
func unquoteValue(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	s = strings.ReplaceAll(s, `\\`, "\x00")
	s = strings.ReplaceAll(s, `\"`, `"`)
	return strings.ReplaceAll(s, "\x00", `\`)
}

// PuTTY's ProxyMethod values. 6 is "SSH to proxy and use port forwarding",
// which is a jump host; the two after it run something on the proxy.
const proxySSH = 6

var proxyNames = map[uint64]string{
	1: "SOCKS 4", 2: "SOCKS 5", 3: "HTTP", 4: "Telnet", 5: "local command",
	7: "SSH, command", 8: "SSH, subsystem",
}

// dword reads a .reg number ("dword:00000016"), 0 when it is not one.
func dword(v string) uint64 {
	h, ok := strings.CutPrefix(strings.TrimSpace(v), "dword:")
	if !ok {
		return 0
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return 0
	}
	return n
}

// parseForward reads one entry of PortForwardings: an optional 4 or 6 (the
// address family), L, R or D, the listening side, and "=target".
func parseForward(s string) (carry.Forward, bool) {
	family := ""
	if s != "" && (s[0] == '4' || s[0] == '6') {
		family, s = s[:1], s[1:]
	}
	if s == "" {
		return carry.Forward{}, false
	}
	kind := map[byte]string{'L': "local", 'R': "remote", 'D': "dynamic"}[s[0]]
	if kind == "" {
		return carry.Forward{}, false
	}
	listen, target, _ := strings.Cut(s[1:], "=")
	f, ok := carry.Parse(kind, listen, target)
	if !ok || family != "6" {
		return f, ok
	}
	// Listens on IPv6: the same place there.
	switch f.LocalAddr {
	case "127.0.0.1":
		f.LocalAddr = "::1"
	case "0.0.0.0":
		f.LocalAddr = "::"
	}
	return f, strings.Contains(f.LocalAddr, ":")
}

// Parse extracts SSH sessions from .reg text.
func Parse(text string) ([]Entry, *Summary, error) {
	sum := &Summary{Warnings: []string{}, NotCarried: []carry.NotCarried{}}
	var entries []Entry

	type session struct {
		name     string
		host     string
		port     uint16
		user     string
		protocol string

		proxyKind uint64
		proxy     carry.Hop
		forwards  string
		keyFile   string
	}
	var cur *session
	flush := func() {
		if cur == nil {
			return
		}
		s := *cur
		cur = nil
		if s.name == "Default Settings" {
			return
		}
		if s.protocol != "ssh" {
			if s.protocol != "" || s.host != "" {
				sum.SkippedNonSSH++
			}
			return
		}
		if s.host == "" {
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("%s: no HostName, skipped", s.name))
			return
		}
		// PuTTY allows user@host in the HostName box.
		if u, h, ok := strings.Cut(s.host, "@"); ok && s.user == "" && u != "" {
			s.user, s.host = u, h
		}
		if s.port == 0 {
			s.port = 22
		}
		e := Entry{Name: s.name, Host: s.host, Port: s.port, User: s.user, KeyFile: s.keyFile}
		switch {
		case s.proxyKind == proxySSH && s.proxy.Host != "":
			h := s.proxy
			e.Proxy = &h
		case s.proxyKind != 0:
			what := "proxy"
			if n := proxyNames[s.proxyKind]; n != "" {
				what += " (" + n + ")"
			}
			e.Left = append(e.Left, what)
		}
		for _, f := range strings.Split(s.forwards, ",") {
			if f = strings.TrimSpace(f); f == "" {
				continue
			}
			if fw, ok := parseForward(f); ok {
				e.Forwards = append(e.Forwards, fw)
			} else {
				e.Left = append(e.Left, "tunnel "+f)
			}
		}
		entries = append(entries, e)
	}

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			path := strings.Trim(line, "[]")
			// Any hive path ending in \Sessions\<name> qualifies -
			// covers PuTTY, KiTTY and portable variants.
			idx := strings.LastIndex(path, `\Sessions\`)
			if idx < 0 {
				continue
			}
			name := path[idx+len(`\Sessions\`):]
			if name == "" || strings.Contains(name, `\`) {
				continue
			}
			cur = &session{name: unescapeName(name)}
			continue
		}
		if cur == nil {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.Trim(strings.TrimSpace(key), `"`)
		switch key {
		case "HostName":
			cur.host = unquoteValue(value)
		case "UserName":
			cur.user = unquoteValue(value)
		case "Protocol":
			cur.protocol = strings.ToLower(unquoteValue(value))
		case "PortNumber":
			v := strings.TrimSpace(value)
			if hexStr, ok := strings.CutPrefix(v, "dword:"); ok {
				if p, err := strconv.ParseUint(hexStr, 16, 32); err == nil && p > 0 && p <= 65535 {
					cur.port = uint16(p)
				}
			}
		case "ProxyMethod":
			cur.proxyKind = dword(value)
		case "ProxyHost":
			cur.proxy.Host = unquoteValue(value)
		case "ProxyUsername":
			cur.proxy.User = unquoteValue(value)
		case "ProxyPort":
			if p := dword(value); p <= 65535 {
				cur.proxy.Port = uint16(p)
			}
		case "PortForwardings":
			cur.forwards = unquoteValue(value)
		case "PublicKeyFile":
			cur.keyFile = unquoteValue(value)
		}
	}
	flush()

	if len(entries) == 0 && sum.SkippedNonSSH == 0 {
		return nil, nil, fmt.Errorf("no PuTTY sessions found - export with: reg export \"HKCU\\Software\\SimonTatham\\PuTTY\\Sessions\" putty.reg")
	}
	return entries, sum, nil
}

// Apply creates the connections flat under rootFolderID ("" = DB
// root). PuTTY has no folder concept, so there is no tree to rebuild.
// Existing connection names are skipped.
func Apply(db *store.DB, entries []Entry, sum *Summary, rootFolderID string) (*Summary, error) {
	existing, err := db.ListConnections(nil)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	byName := map[string]*store.Connection{}
	for i := range existing {
		byName[existing[i].Name] = &existing[i]
	}

	// PuTTY and KiTTY can both hold a session of one name: the first counts.
	seen := map[string]bool{}
	entries = slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool {
		if seen[e.Name] {
			sum.ConnectionsSkipped++
			return true
		}
		seen[e.Name] = true
		return false
	})

	folder, err := carry.NewFolder(db, rootFolderID)
	if err != nil {
		return nil, err
	}

	// Two passes: a session may name one further down as its proxy.
	ids := map[string]string{} // session -> connection to link to
	created := map[string]bool{}
	var made []string
	sessions := map[string]Entry{}
	for _, e := range entries {
		sessions[e.Name] = e
		if c := byName[e.Name]; c != nil {
			sum.ConnectionsSkipped++
			if carry.Same(db, c, e.Host, e.User, e.Port) {
				ids[e.Name] = c.ID
			}
			continue
		}
		o := e.overrides()
		listed := folder.Trim(e.Name, &o, "")
		in := store.NewConnection{Name: e.Name, Hostname: e.Host, Overrides: o}
		if e.KeyFile != "" {
			in.Notes = "PuTTY key file (not imported): " + e.KeyFile
		}
		if rootFolderID != "" {
			f := rootFolderID
			in.FolderID = &f
		}
		c, err := db.CreateConnection(in)
		if err != nil {
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("create %s: %v", e.Name, err))
			continue
		}
		listed()
		sum.ConnectionsCreated++
		ids[e.Name], created[e.Name] = c.ID, true
		made = append(made, c.ID)
	}

	var left carry.Left
	for _, e := range entries {
		if !created[e.Name] {
			continue
		}
		for _, w := range e.Left {
			left.Add(w, e.Name)
		}
		if e.KeyFile != "" {
			sum.KeyFilesNoted++
		}
		if e.Proxy != nil {
			hops := proxyHops(*e.Proxy, e.Name, entries, sessions, ids, 0)
			o := e.overrides()
			o.JumpHost = carry.Chain(hops)
			listed := folder.Trim(e.Name, &o, carry.HopNames(hops))
			if err := carry.SetRoute(db, e.Name, ids[e.Name], o, made); err != nil {
				return nil, err
			}
			listed()
			if slices.ContainsFunc(hops, func(h carry.Hop) bool { return h.ID != "" }) {
				sum.JumpLinked++
			}
		}
		n, errs := carry.CreateForwards(db, ids[e.Name], e.Forwards)
		sum.ForwardsCreated += n
		for _, m := range errs {
			sum.Warnings = append(sum.Warnings, e.Name+": "+m)
		}
	}
	sum.NotCarried, sum.FromFolder, sum.OwnValues = left.List(), folder.Left(), folder.Own()
	return sum, nil
}

// proxyHops is the way to an SSH proxy: the proxy alone when it is linked (its
// connection knows its own way), else with the proxies of the session it names
// in front of it.
func proxyHops(p carry.Hop, self string, entries []Entry, sessions map[string]Entry, ids map[string]string, depth int) []carry.Hop {
	hop := linkProxy(p, self, entries, sessions, ids)
	if e, ok := sessions[p.Host]; ok && hop.ID == "" && p.Host != self && e.Proxy != nil && depth < 8 {
		return append(proxyHops(*e.Proxy, e.Name, entries, sessions, ids, depth+1), hop)
	}
	return []carry.Hop{hop}
}

// linkProxy points an SSH proxy at the imported session it stands for: the
// one it names (PuTTY takes a session name there), or the one with the same
// host, port and user. Without one the proxy stays written out.
func linkProxy(p carry.Hop, self string, entries []Entry, sessions map[string]Entry, ids map[string]string) carry.Hop {
	if e, ok := sessions[p.Host]; ok && p.Host != self {
		if p.User == "" {
			p.User = e.User
		}
		p.Host, p.Port = e.Host, e.Port
		if p.User == e.User && ids[e.Name] != "" {
			p.ID, p.Name = ids[e.Name], e.Name
			return p
		}
	}
	port := func(n uint16) uint16 {
		if n == 0 {
			return 22
		}
		return n
	}
	for _, e := range entries {
		if e.Name != self && ids[e.Name] != "" && strings.EqualFold(e.Host, p.Host) &&
			port(e.Port) == port(p.Port) && (p.User == "" || p.User == e.User) {
			p.ID = ids[e.Name]
			return p
		}
	}
	return p
}

func (e Entry) overrides() store.InheritableSettings {
	o := store.InheritableSettings{}
	if e.User != "" {
		u := e.User
		o.Username = &u
	}
	if e.Port != 22 {
		p := e.Port
		o.Port = &p
	}
	return o
}
