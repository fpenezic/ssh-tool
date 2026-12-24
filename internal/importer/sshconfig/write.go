package sshconfig

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// HostLines is a host as the app writes it into its own config file. An empty
// field is left out, so that what the config says for more hosts applies.
type HostLines struct {
	Name    string `json:"name"`
	Address string `json:"address"` // HostName; empty: the name is the address
	User    string `json:"user"`
	Port    int    `json:"port"`
	Jump    string `json:"jump"` // ProxyJump as written: hops with commas, or "none"
	Key     string `json:"key"`  // IdentityFile, for ssh in a terminal: the app reads no key from disk
}

// badChars are what ssh refuses in a host or user name, a shell's own
// characters.
const badChars = "'`\"$\\;&<>|(){}"

// Clean trims the fields and refuses what would not read back as the same
// value, in the app or in ssh.
func (h HostLines) Clean() (HostLines, error) {
	h.Name, h.User = strings.TrimSpace(h.Name), strings.TrimSpace(h.User)
	h.Address = strings.TrimSpace(h.Address)
	if a := h.Address; strings.HasPrefix(a, "[") && strings.HasSuffix(a, "]") {
		h.Address = a[1 : len(a)-1]
	}
	switch {
	case h.Name == "":
		return h, errors.New("the host needs a name")
	case !plainHost(h.Name) || strings.ContainsAny(h.Name, ":%"):
		return h, fmt.Errorf("%q cannot be a name in an ssh config: no spaces, wildcards or special characters", h.Name)
	case h.Address != "" && !address(h.Address):
		return h, fmt.Errorf("%q is not a host name or an IP address (the port has its own field)", h.Address)
	case h.Port < 0 || h.Port > 65535:
		return h, fmt.Errorf("port %d is out of range", h.Port)
	}
	if err := checkUser(h.User); err != nil {
		return h, err
	}
	h.Key = strings.TrimSpace(h.Key)
	if strings.Contains(h.Key, `"`) || strings.Contains(h.Key, `\\`) || strings.HasSuffix(h.Key, `\`) ||
		strings.ContainsFunc(h.Key, func(r rune) bool { return r != ' ' && unprintable(r) }) {
		return h, fmt.Errorf("key file %q has characters that an ssh config cannot carry", h.Key)
	}
	for i := 0; i < len(h.Key); i++ {
		if h.Key[i] != '%' {
			continue
		}
		// ssh gives up on the host at a token it does not know.
		if i++; i == len(h.Key) || !strings.ContainsRune("%CdhijkLlnpru", rune(h.Key[i])) {
			return h, fmt.Errorf("key file %q: ssh reads %% as the start of a token, write %%%% for the sign itself", h.Key)
		}
	}
	hops := strings.FieldsFunc(h.Jump, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	h.Jump = strings.Join(hops, ",")
	if strings.EqualFold(h.Jump, "none") {
		h.Jump = "none"
		return h, nil
	}
	for _, hop := range hops {
		user, host := "", hop
		if i := strings.LastIndex(hop, "@"); i >= 0 {
			if user, host = hop[:i], hop[i+1:]; user == "" {
				return h, fmt.Errorf("jump host %q: the user is missing", hop)
			}
		}
		if err := checkUser(user); err != nil {
			return h, fmt.Errorf("jump host %q: %w", hop, err)
		}
		if strings.Contains(user, `\`) && runtime.GOOS != "windows" {
			// ssh hands it to a shell as it is, which takes the backslash out.
			return h, fmt.Errorf("jump host %q: ssh loses the backslash of a user written here. Set the user on the jump host's own entry instead", hop)
		}
		if name, port, err := net.SplitHostPort(host); err == nil {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return h, fmt.Errorf("jump host %q: %q is not a port", hop, port)
			}
			host = name
		} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		} else if strings.Contains(host, ":") {
			return h, fmt.Errorf("jump host %q: write an IPv6 address in [brackets]", hop)
		}
		if !address(host) || strings.Contains(host, "%") || strings.EqualFold(host, "none") {
			return h, fmt.Errorf("jump host %q: want [user@]host[:port]", hop)
		}
		if host == h.Name {
			return h, fmt.Errorf("%s cannot be its own jump host", h.Name)
		}
	}
	return h, nil
}

func plainHost(s string) bool {
	return s != "" && len(s) <= 255 && s[0] != '-' && !strings.ContainsAny(s, badChars+"*?!,#@/[]=") && !strings.ContainsFunc(s, unprintable)
}

func unprintable(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }

func address(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return plainHost(s)
	}
	return plainHost(s) && !strings.ContainsAny(s, ":%")
}

func checkUser(s string) error {
	// DOMAIN\name is a user; two backslashes would read back as one. Newer
	// versions of ssh fill in % and ${}.
	bad := strings.ReplaceAll(badChars, `\`, "") + "%,#"
	if strings.HasPrefix(s, "-") || strings.HasSuffix(s, `\`) || strings.Contains(s, `\\`) ||
		strings.ContainsAny(s, bad) || strings.ContainsFunc(s, unprintable) {
		return fmt.Errorf("user %q has characters that an ssh config cannot carry", s)
	}
	return nil
}

// lines are the settings under the Host line.
func (h HostLines) lines() []string {
	var out []string
	add := func(k, v string) {
		if v != "" {
			out = append(out, "    "+k+" "+v)
		}
	}
	add("HostName", strings.ReplaceAll(h.Address, "%", "%%"))
	add("User", h.User)
	if h.Port != 0 {
		add("Port", strconv.Itoa(h.Port))
	}
	add("ProxyJump", h.Jump)
	if strings.ContainsAny(h.Key, " #'") {
		add("IdentityFile", `"`+h.Key+`"`)
	} else {
		add("IdentityFile", h.Key)
	}
	return out
}

// section is a Host line and what is under it: lines[from:to]. Blank lines and
// comments at its end are not part of it, they may be about the next one.
type section struct {
	names    []string
	from, to int
}

func sections(lines []string) []section {
	var out []section
	open := false
	for i, l := range lines {
		l = strings.TrimSpace(strings.TrimPrefix(l, "\ufeff")) // an editor's mark at the start
		if l == "" || l[0] == '#' {
			continue
		}
		key, val := splitKV(l)
		switch strings.ToLower(key) {
		case "host":
			out = append(out, section{names: words(val), from: i, to: i + 1})
			open = true
		case "match":
			open = false
		default:
			if open {
				out[len(out)-1].to = i + 1
			}
		}
	}
	return out
}

// ownSection finds the one section that is about name and nothing else.
func ownSection(lines []string, name string) (section, bool) {
	for _, s := range sections(lines) {
		if len(s.names) == 1 && s.names[0] == name {
			return s, true
		}
	}
	return section{}, false
}

func splitLines(text string) (lines []string, eol string) {
	eol = "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), eol
}

// OwnHosts are the names with a section of their own in text, those ReadHost
// finds.
func OwnHosts(text string) map[string]bool {
	lines, _ := splitLines(text)
	out := map[string]bool{}
	for _, s := range sections(lines) {
		if len(s.names) == 1 {
			out[s.names[0]] = true
		}
	}
	return out
}

// ReadHost is what text says under "Host name", and whether it has such a
// section of its own (one shared with other names is not).
func ReadHost(text, name string) (HostLines, bool) {
	lines, _ := splitLines(text)
	s, ok := ownSection(lines, name)
	if !ok {
		return HostLines{}, false
	}
	h := HostLines{Name: name}
	seen := map[string]bool{}
	for _, l := range lines[s.from+1 : s.to] {
		key, val := splitKV(strings.TrimSpace(l))
		key = strings.ToLower(key)
		w := words(val)
		if seen[key] || len(w) == 0 {
			continue
		}
		seen[key] = true // the first one counts
		switch key {
		case "hostname":
			h.Address = strings.NewReplacer("%%", "%", "%h", name).Replace(w[0])
		case "user":
			h.User = w[0]
		case "port":
			h.Port, _ = strconv.Atoi(w[0])
		case "proxyjump":
			h.Jump = w[0]
		case "identityfile":
			h.Key = w[0]
		}
	}
	return h, true
}

// SetHost writes h into text: into the section it has, where all other
// settings stay, or as a new one at the end.
func SetHost(text string, h HostLines) string {
	lines, eol := splitLines(text)
	s, ok := ownSection(lines, h.Name)
	if !ok {
		text = strings.TrimRight(text, "\r\n")
		if text != "" {
			text += eol + eol
		}
		return text + strings.Join(append([]string{"Host " + h.Name}, h.lines()...), eol) + eol
	}
	keys := 0
	kept := slices.DeleteFunc(slices.Clone(lines[s.from+1:s.to]), func(l string) bool {
		key, _ := splitKV(strings.TrimSpace(l))
		if strings.EqualFold(key, "identityfile") { // all of them count; the form shows the first
			keys++
			return h.Key == "" || keys == 1
		}
		return slices.Contains([]string{"hostname", "user", "port", "proxyjump"}, strings.ToLower(key))
	})
	return strings.Join(slices.Concat(lines[:s.from+1], h.lines(), kept, lines[s.to:]), eol)
}

// RemoveHost takes the section of name out of text.
func RemoveHost(text, name string) string {
	lines, eol := splitLines(text)
	s, ok := ownSection(lines, name)
	if !ok {
		return text
	}
	before, after := lines[:s.from], lines[s.to:]
	for len(after) > 1 && strings.TrimSpace(after[0]) == "" && (len(before) == 0 || strings.TrimSpace(before[len(before)-1]) == "") {
		after = after[1:]
	}
	return strings.Join(slices.Concat(before, after), eol)
}

// Jump is the entry's ProxyJump as it would be written.
func (e Entry) Jump() string {
	if e.Direct() {
		return "none"
	}
	return strings.Join(e.ProxyJump, ",")
}
