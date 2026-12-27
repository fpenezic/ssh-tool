// Package sshconfig parses an OpenSSH client config (~/.ssh/config or
// equivalent) and writes the resulting Host entries into the store as
// connections. A wildcard host ("*", "*.internal") is not a connection of
// its own; what it sets applies to the hosts it matches, as in ssh.
//
// Settings are worked out the way ssh does it: the file is read from the
// top, every block whose patterns match the alias applies, and the first
// value of a setting wins (IdentityFile and the forwards add up).
//
// Mapping
// -------
//   Host alias          -> Connection.Name (and Hostname if no HostName)
//   HostName x          -> Connection.Hostname (%h is the alias)
//   User x              -> Overrides.Username
//   Port n              -> Overrides.Port
//   ProxyJump a,b,c     -> Overrides.JumpHost chain (linear: a -> b -> c),
//                          linked to the connections of the same config
//   ProxyCommand ssh -W %h:%p x -> the same as ProxyJump x
//   LocalForward, RemoteForward, DynamicForward -> port forwards
//   ServerAliveInterval -> Overrides.KeepaliveInterval
//   IdentityFile p      -> Connection.Notes (informational; we never
//                          slurp private keys off disk automatically)
//
// Match blocks on host, originalhost, user and all are worked out; one that
// asks for more (exec, network) is listed with the hosts it may apply to.
//
// All other keywords are recorded as Notes and listed in the summary, so
// the user can decide what to do about them.

package sshconfig

import (
	"bufio"
	"fmt"
	"net"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"ssh-tool/internal/importer/carry"
	"ssh-tool/internal/store"
)

// Entry is one host of the config with everything that applies to it.
type Entry struct {
	Alias      string
	HostName   string
	User       string
	Port       int
	ProxyJump  []string // already split on commas, leftmost = first hop
	KeepAlive  int      // ServerAliveInterval, seconds
	IdentFile  []string
	Forwards   []carry.Forward
	OtherLines []string
	// AlsoKnownAs are further names of the same Host line that lead to the
	// very same place: one connection, the names kept as tags.
	AlsoKnownAs []string

	proxySet bool // ProxyJump / ProxyCommand decided, "none" included
	aliveSet bool
	aliveOK  bool // KeepAlive holds a value, 0 = off included
	clearSet bool // ClearAllForwardings decided
	noFwd    bool
}

// directive is one line: its words as ssh splits them (quotes and a trailing
// comment gone), and val, the rest of the line, for the few that take it whole.
type directive struct {
	key, val, raw string
	args          []string
}

func (d directive) arg() string {
	if len(d.args) == 0 {
		return ""
	}
	return d.args[0]
}

// words splits the rest of a line the way ssh does: quotes group, a backslash
// escapes a quote, a space or itself, and a word that starts with # begins a
// comment. A quote left open, which ssh refuses, is taken as it stands.
func words(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		if s[i] == '#' {
			break
		}
		var w strings.Builder
		quote := byte(0)
		for ; i < len(s); i++ {
			c := s[i]
			switch {
			case c == '\\' && i+1 < len(s) && (strings.IndexByte(`"'\`, s[i+1]) >= 0 || quote == 0 && s[i+1] == ' '):
				i++
				w.WriteByte(s[i])
				continue
			case quote == 0 && (c == ' ' || c == '\t'):
			case quote == 0 && (c == '"' || c == '\''):
				quote = c
				continue
			case quote != 0 && c == quote:
				quote = 0
				continue
			default:
				w.WriteByte(c)
				continue
			}
			break
		}
		if quote != 0 {
			return strings.Fields(s)
		}
		out = append(out, w.String())
	}
	return out
}

// block is one Host or Match section; the lines before the first are one that
// matches everything.
type block struct {
	patterns []string
	match    []criterion // of a Match section; patterns is nil then
	raw      string      // its line, for a Match section
	lines    []directive
	// An Include splits the section it is in: what follows it is a section
	// that applies when that one did (again, its index + 1), and the sections
	// of the included file apply only within it.
	again  int
	within []int
	// Where a Host line stands: the included file, "" for the config itself,
	// and the line, from 1.
	path string
	line int
}

// names: a Host line that spells the name out, in a file that is read for it.
func (b block) names(name string, applied []bool) bool {
	return b.again == 0 && slices.Contains(b.patterns, name) && !slices.ContainsFunc(b.within, func(w int) bool { return !applied[w] })
}

// File is a file an Include brings in.
type File struct{ Path, Text string }

// criterion is one condition of a Match line.
type criterion struct {
	key, val string
	neg      bool
}

// criteria reads the conditions of a Match line: "host a,b !user x", "all".
func criteria(args []string) []criterion {
	var out []criterion
	for i := 0; i < len(args); i++ {
		k, v, hasVal := strings.Cut(strings.TrimPrefix(args[i], "!"), "=")
		c := criterion{key: strings.ToLower(k), val: v, neg: strings.HasPrefix(args[i], "!")}
		if !hasVal && !slices.Contains([]string{"all", "final", "canonical"}, c.key) && i+1 < len(args) {
			i++
			c.val = args[i]
		}
		out = append(out, c)
	}
	return out
}

// applies reports whether the block applies to the entry as read so far, and
// whether that could be told: ssh looks at the HostName and User set above a
// Match line, not at the ones below it.
func (b block) applies(e *Entry) (yes, known bool) {
	if b.match == nil {
		return b.matches(e.Alias), true
	}
	known = true
	for _, c := range b.match {
		var hit bool
		switch c.key {
		case "all":
			hit = true
		case "host":
			hit = matchList(c.val, strings.NewReplacer("%%", "%", "%h", e.Alias).Replace(e.host()))
		case "originalhost":
			hit = matchList(c.val, e.Alias)
		case "user":
			if e.User == "" { // the name of whoever runs ssh
				known = false
				continue
			}
			hit = matchPatterns(strings.Split(c.val, ","), e.User) // case counts
		default:
			known = false
			continue
		}
		if hit == c.neg {
			return false, true
		}
	}
	return known, known
}

func matchList(list, name string) bool {
	return matchPatterns(strings.Split(strings.ToLower(list), ","), strings.ToLower(name))
}

// matches reports whether the block applies to alias: one pattern matches
// and no negated one does.
func (b block) matches(alias string) bool {
	return matchPatterns(b.patterns, alias) // case counts, unlike in Match host
}

// matchPatterns is ssh's pattern list: one matches and no negated one does.
func matchPatterns(patterns []string, name string) bool {
	hit := false
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		ok, err := path.Match(escapeClass(strings.TrimPrefix(p, "!")), name)
		if err != nil || !ok {
			continue
		}
		if neg {
			return false
		}
		hit = true
	}
	return hit
}

// escapeClass keeps path.Match to ssh's own two wildcards, * and ?.
func escapeClass(p string) string {
	return strings.NewReplacer(`\`, `\\`, "[", `\[`).Replace(p)
}

// Parsed is the outcome of Parse.
type Parsed struct {
	Entries []Entry
	// Left is what in the file as a whole was not read: included files, and
	// Match blocks with the hosts they may apply to.
	Left []carry.NotCarried

	blocks []block
}

// Parse reads the config text and returns one Entry per host alias that is
// not a pattern, in file order.
func Parse(text string) (*Parsed, error) { return ParseFiles(text, nil) }

// maxIncludeDepth is ssh's own limit on files that include files.
const maxIncludeDepth = 16

// ParseFiles is Parse for a config that may pull in others: include returns
// the texts an Include argument stands for, in order. nil lists the Include
// lines as not read.
func ParseFiles(text string, include func(arg string) []File) (*Parsed, error) {
	blocks := []block{{patterns: []string{"*"}}}
	var aliases []string
	var left carry.Left
	seen := map[string]bool{}
	var read func(path, text string, within []int, depth int) error
	read = func(path, text string, within []int, depth int) error {
		scanner := bufio.NewScanner(strings.NewReader(text))
		scanner.Buffer(make([]byte, 1024), 1024*1024)
		for n := 1; scanner.Scan(); n++ {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, val := splitKV(line)
			if key == "" {
				continue
			}
			switch strings.ToLower(key) {
			case "match":
				blocks = append(blocks, block{match: criteria(words(val)), raw: line, within: within})
				continue
			case "include":
				if include == nil || depth >= maxIncludeDepth {
					left.Add(line, "")
					continue
				}
				at := len(blocks) - 1
				if blocks[at].again > 0 {
					at = blocks[at].again - 1
				}
				resume := block{patterns: blocks[at].patterns, again: at + 1}
				for _, arg := range words(val) {
					for _, f := range include(arg) {
						blocks = append(blocks, resume)
						if err := read(f.Path, f.Text, append(slices.Clone(within), at), depth+1); err != nil {
							return err
						}
					}
				}
				blocks = append(blocks, resume)
				continue
			case "host":
				// One Host line can name several aliases; each becomes a
				// connection of its own.
				ps := words(val)
				blocks = append(blocks, block{patterns: ps, within: within, path: path, line: n})
				for _, a := range ps {
					if !strings.ContainsAny(a, "*?!") && !seen[a] {
						seen[a] = true
						aliases = append(aliases, a)
					}
				}
				continue
			}
			b := &blocks[len(blocks)-1]
			b.lines = append(b.lines, directive{key: key, val: val, raw: line, args: words(val)})
		}
		return scanner.Err()
	}
	if err := read("", text, nil, 0); err != nil {
		return nil, err
	}
	out := &Parsed{blocks: blocks}
	for _, a := range aliases {
		e, applied, undecided := settle(blocks, a)
		for _, l := range undecided {
			left.Add(blocks[l].summary(), a)
		}
		// Named only in files that are included for others: ssh would find
		// nothing for it either.
		if !slices.ContainsFunc(blocks, func(b block) bool { return b.names(a, applied) }) {
			continue
		}
		if i := sameHost(out.Entries, e, blocks); i >= 0 {
			out.Entries[i].AlsoKnownAs = append(out.Entries[i].AlsoKnownAs, a)
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	out.Left = left.List()
	return out, nil
}

// settle works out what applies to one name: the entry, the blocks that did,
// and the Match lines that could not be decided. Those in assume are taken to
// apply.
func settle(blocks []block, a string, assume ...int) (e Entry, applied []bool, undecided []int) {
	e = Entry{Alias: a}
	applied = make([]bool, len(blocks))
	for i, b := range blocks {
		yes, known := false, true
		switch {
		case b.again > 0:
			yes = applied[b.again-1]
		case slices.ContainsFunc(b.within, func(w int) bool { return !applied[w] }):
		default:
			yes, known = b.applies(&e)
		}
		if !known && slices.Contains(assume, i) {
			yes, known = true, true
		}
		applied[i] = yes
		if !known {
			undecided = append(undecided, i)
		}
		if !yes {
			continue
		}
		for _, d := range b.lines {
			applyDirective(&e, d)
		}
	}
	e.HostName = strings.NewReplacer("%%", "%", "%h", a).Replace(e.HostName)
	// "ssh -W %h:%p %r@bastion": the hop is dialled as the host's user.
	port := e.Port
	if port == 0 {
		port = 22
	}
	tokens := strings.NewReplacer("%%", "%", "%r", e.User, "%h", e.host(), "%n", a, "%p", strconv.Itoa(port))
	for i, h := range e.ProxyJump {
		e.ProxyJump[i] = strings.TrimPrefix(tokens.Replace(h), "@")
	}
	if e.noFwd { // ssh would not open them either
		e.Forwards = nil
	}
	return e, applied, undecided
}

// Lookup is what ssh would use for a name no Host line spells out: the
// settings of the patterns it matches. A jump host is often such a name.
func (p *Parsed) Lookup(name string) *Entry {
	e, _, _ := settle(p.blocks, name)
	return &e
}

// Possible is what ssh would use for name if a Match block that cannot be judged
// did apply, one outcome for each such block. When all of them have a value
// right, none of the blocks comes in before it. A block may bring up others,
// those of a file it includes: they are tried with it applying.
func (p *Parsed) Possible(name string) []Entry {
	var out []Entry
	seen := map[int]bool{}
	var try func(assume []int)
	try = func(assume []int) {
		e, _, undecided := settle(p.blocks, name, assume...)
		if len(assume) > 0 {
			out = append(out, e)
		}
		undecided = slices.DeleteFunc(undecided, func(i int) bool { return seen[i] })
		for _, i := range undecided {
			seen[i] = true
		}
		for _, i := range undecided {
			try(append(slices.Clone(assume), i))
		}
	}
	try(nil)
	return out
}

// summary is a Match line with the settings under it.
func (b block) summary() string {
	var keys []string
	for _, d := range b.lines {
		if !slices.Contains(keys, d.key) {
			keys = append(keys, d.key)
		}
	}
	if len(keys) == 0 {
		return b.raw
	}
	return b.raw + " (" + strings.Join(keys, ", ") + ")"
}

// sameHost finds the entry that e is another name of: named on one Host
// line, and with everything about them equal. Without a HostName the name is
// the address, so those are different machines.
func sameHost(entries []Entry, e Entry, blocks []block) int {
	if e.HostName == "" {
		return -1
	}
	own := slices.DeleteFunc(slices.Clone(blocks), func(b block) bool { return !slices.Contains(b.patterns, e.Alias) })
	for i, o := range entries {
		if !slices.ContainsFunc(own, func(b block) bool { return slices.Contains(b.patterns, o.Alias) }) {
			continue
		}
		x, y := e, o
		x.Alias, y.Alias, y.AlsoKnownAs = "", "", nil
		if reflect.DeepEqual(x, y) {
			return i
		}
	}
	return -1
}

// minor are settings of the ssh program itself, or ones that only tune a
// connection: they stay in the notes, but nobody has to act on them.
var minor = map[string]bool{
	"controlmaster": true, "controlpath": true, "controlpersist": true, "addkeystoagent": true,
	"serveralivecountmax": true, "tcpkeepalive": true, "compression": true, "identitiesonly": true,
	"hashknownhosts": true, "visualhostkey": true, "usekeychain": true, "loglevel": true,
	"connecttimeout": true, "connectionattempts": true, "updatehostkeys": true, "checkhostip": true,
	"preferredauthentications": true, "exitonforwardfailure": true, "batchmode": true, "ignoreunknown": true,
}

// repeatable are settings ssh collects instead of taking the first one.
var repeatable = map[string]bool{"certificatefile": true, "sendenv": true}

// applyDirective sets one directive on an entry. As in OpenSSH the first
// value read wins for single-valued keys; IdentityFile and the forwards
// accumulate.
func applyDirective(e *Entry, d directive) {
	val := d.arg()
	other := func() {
		for _, l := range e.OtherLines {
			if l == d.raw || strings.EqualFold(firstWord(l), d.key) && !repeatable[strings.ToLower(d.key)] {
				return // the first one wins
			}
		}
		e.OtherLines = append(e.OtherLines, d.raw)
	}
	forward := func(kind string) {
		f := d.args
		var target string
		if len(f) > 1 {
			target = f[1]
		}
		if len(f) == 0 {
			return
		}
		fw, ok := carry.Parse(kind, f[0], target)
		if !ok { // a socket path, or a form the app has no counterpart for
			e.OtherLines = append(e.OtherLines, d.raw)
			return
		}
		e.Forwards = append(e.Forwards, fw)
	}
	switch strings.ToLower(d.key) {
	case "hostname":
		if e.HostName == "" {
			e.HostName = val
		}
	case "user":
		if e.User == "" {
			e.User = val
		}
	case "port":
		if n, err := strconv.Atoi(val); err != nil || n <= 0 || n > 65535 {
			other()
		} else if e.Port == 0 {
			e.Port = n
		}
	case "serveraliveinterval":
		if e.aliveSet {
			return
		}
		e.aliveSet = true
		if n, ok := seconds(val); ok {
			e.KeepAlive, e.aliveOK = n, true
		} else {
			other()
		}
	case "clearallforwardings":
		if !e.clearSet {
			e.clearSet, e.noFwd = true, strings.EqualFold(val, "yes") || strings.EqualFold(val, "true")
		}
	case "proxyjump":
		if e.proxySet {
			return
		}
		e.proxySet = true
		for _, hop := range strings.Split(val, ",") {
			hop = strings.TrimPrefix(strings.TrimSpace(hop), "ssh://")
			if hop != "" && !strings.EqualFold(hop, "none") {
				e.ProxyJump = append(e.ProxyJump, hop)
			}
		}
	case "proxycommand":
		if e.proxySet {
			return
		}
		e.proxySet = true
		if hop := jumpOfCommand(d.val); hop != "" {
			e.ProxyJump = []string{hop}
		} else if !strings.EqualFold(val, "none") {
			other()
		}
	case "identityfile":
		e.IdentFile = append(e.IdentFile, val)
	case "localforward":
		forward("local")
	case "remoteforward":
		forward("remote")
	case "dynamicforward":
		forward("dynamic")
	default:
		other()
	}
}

// seconds reads an ssh time: "30", "1m", "1h30m".
func seconds(s string) (int, bool) {
	units := map[byte]int{'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}
	const limit = 1 << 30
	total, n, digits := 0, 0, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			n, digits = n*10+int(c-'0'), true
			if n > limit {
				return 0, false
			}
			continue
		}
		u := units[c|0x20]
		if u == 0 || !digits || n > limit/u {
			return 0, false
		}
		if total += n * u; total > limit {
			return 0, false
		}
		n, digits = 0, false
	}
	if s == "" {
		return 0, false
	}
	return total + n, true
}

func firstWord(line string) string {
	k, _ := splitKV(line)
	return k
}

// jumpOfCommand returns the jump host of the old way to write ProxyJump,
// "ssh [-q] -W %h:%p [-p port] [-l user] [user@]host", and "" for any other
// command.
func jumpOfCommand(cmd string) string {
	f := words(cmd)
	if len(f) == 1 { // the whole command in quotes
		f = words(f[0])
	}
	if len(f) > 0 && f[0] == "exec" {
		f = f[1:]
	}
	if n := len(f); n > 0 && (f[n-1] == "2>/dev/null" || strings.EqualFold(f[n-1], "2>nul")) {
		f = f[:n-1]
	}
	if len(f) == 0 {
		return ""
	}
	prog := strings.ToLower(f[0])
	if prog = prog[strings.LastIndexAny(prog, `/\`)+1:]; prog != "ssh" && prog != "ssh.exe" {
		return ""
	}
	host, port, user, w := "", "", "", false
	for i := 1; i < len(f); i++ {
		switch {
		case f[i] == "-W" && i+1 < len(f) && strings.Trim(f[i+1], "[]") != "" && strings.ReplaceAll(strings.ReplaceAll(f[i+1], "[", ""), "]", "") == "%h:%p":
			w = true
			i++
		// Quiet, agent and terminal: nothing about the way.
		case slices.Contains([]string{"-q", "-A", "-a", "-T", "-x"}, f[i]):
		case f[i] == "-l" && i+1 < len(f):
			if user == "" { // the first one counts, here or before the @
				user = f[i+1]
			}
			i++
		case f[i] == "-p" && i+1 < len(f):
			port = f[i+1]
			i++
		case strings.HasPrefix(f[i], "-") || host != "":
			return ""
		default:
			host = f[i]
			if at := strings.LastIndex(host, "@"); at > 0 {
				if user == "" {
					user = host[:at]
				}
				host = host[at+1:]
			}
		}
	}
	// What a shell would make of it is not known here.
	if !w || host == "" || strings.ContainsAny(user+host+port, "$`(){}<>|&;*?~") {
		return ""
	}
	if user != "" {
		host = user + "@" + host
	}
	if port != "" {
		return host + ":" + port
	}
	return host
}

// splitHop reads a ProxyJump hop, [user@]host[:port] (host may be a
// bracketed IPv6 address).
func splitHop(hop string) (user, host string, port uint16) {
	host = hop
	if i := strings.LastIndex(host, "@"); i > 0 {
		user, host = host[:i], host[i+1:]
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
			return user, h, uint16(n)
		}
		return user, h, 0
	}
	return user, strings.Trim(host, "[]"), 0
}

// splitKV understands both "Key Value" and "Key = Value".
func splitKV(line string) (string, string) {
	if i := strings.IndexAny(line, " \t="); i >= 0 {
		k := strings.TrimSpace(line[:i])
		v := strings.TrimSpace(strings.TrimLeft(line[i:], " \t="))
		return k, v
	}
	return line, ""
}

// IdentityKey is a key file and the imported connections that sign in with it.
type IdentityKey struct {
	Path          string   `json:"path"`
	ConnectionIDs []string `json:"connection_ids"`
	Hosts         []string `json:"hosts"`
}

// keyPath fills in what an IdentityFile says about the host (%h, %n, %p, %r),
// name being the one it is called by.
// %% and the home folder are left to whoever opens the file; so is a user the
// config does not name.
func (e *Entry) keyPath(path, name string) string {
	port := e.Port
	if port == 0 {
		port = 22
	}
	with := []string{"%%", "%%", "%h", e.host(), "%n", name, "%p", strconv.Itoa(port)}
	if e.User != "" {
		with = append(with, "%r", e.User)
	}
	return strings.NewReplacer(with...).Replace(path)
}

// Summary mirrors the RDM import summary shape so the UI can reuse the
// same rendering pattern.
type Summary struct {
	ConnectionsCreated int                `json:"connections_created"`
	ConnectionsSkipped int                `json:"connections_skipped"`
	AliasesMerged      int                `json:"aliases_merged"`
	JumpLinked         int                `json:"jump_linked"`     // connections whose jump hosts are links
	JumpUnresolved     []carry.NotCarried `json:"jump_unresolved"` // with the connections that go through each
	JumpExisting       []string           `json:"jump_existing"`   // linked to a connection from before, by name
	ForwardsCreated    int                `json:"forwards_created"`
	IdentityFilesNoted int                `json:"identity_files_noted"`
	IdentityKeys       []IdentityKey      `json:"identity_keys"` // every IdentityFile, with its hosts
	NotCarried         []carry.NotCarried `json:"not_carried"`
	FromFolder         []carry.NotCarried `json:"from_folder"` // left out, the folder gives the same
	OwnValues          []carry.NotCarried `json:"own_values"`  // set on the connection, the folder gives none or another
	Warnings           []string           `json:"warnings"`
}

// Apply persists the parsed entries into db. Connections land under
// rootFolderID (empty string = DB root). Existing connections with the
// same Name are left alone.
//
// A jump host that is another host of the config is linked to its
// connection, so what is set there later (a VPN, a password) counts for
// every host behind it. Any other one is written out, and named in
// Summary.JumpUnresolved.
func Apply(db *store.DB, cfg *Parsed, rootFolderID string) (*Summary, error) {
	sum := &Summary{JumpUnresolved: []carry.NotCarried{}, JumpExisting: []string{}, IdentityKeys: []IdentityKey{}, Warnings: []string{}}
	var left carry.Left
	for _, l := range cfg.Left {
		left.Add(l.What, "")
		for _, h := range l.Hosts {
			left.Add(l.What, h)
		}
	}

	// Existing connections by name: a duplicate is skipped, but can still be
	// the jump host of a new one if it is the same machine.
	existing, err := db.ListConnections(nil)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	byName := map[string]*store.Connection{}
	count := map[string]int{}
	for i := range existing {
		byName[existing[i].Name] = &existing[i]
		count[existing[i].Name]++
	}
	// before finds the connection a hop means that this config does not
	// describe: a config brought over in parts names its bastion the same.
	before := func(user, name string, port uint16) string {
		c := byName[name]
		if c == nil || count[name] != 1 {
			return ""
		}
		if port == 0 {
			port = carry.Port(db, c.ID)
		}
		if !carry.Same(db, c, c.Hostname, user, port) {
			return ""
		}
		return c.ID
	}
	folder, err := carry.NewFolder(db, rootFolderID)
	if err != nil {
		return nil, err
	}
	fromBefore := map[string]bool{}

	byAlias := map[string]Entry{}
	alias := func(e Entry, id string, ids map[string]string) {
		for _, n := range e.AlsoKnownAs {
			byAlias[n], ids[n] = e, id
		}
	}
	ids := map[string]string{} // alias -> connection to link to
	created := map[string]bool{}
	var made []string
	for _, e := range cfg.Entries {
		byAlias[e.Alias] = e
		if c := byName[e.Alias]; c != nil {
			sum.ConnectionsSkipped++
			if carry.Same(db, c, e.host(), e.User, uint16(e.Port)) {
				ids[e.Alias] = c.ID
			}
			alias(e, ids[e.Alias], ids)
			continue
		}
		o := e.overrides()
		listed := folder.Trim(e.Alias, &o, "")
		in := store.NewConnection{Name: e.Alias, Hostname: e.host(), Overrides: o, Notes: buildNotes(e), Tags: e.AlsoKnownAs}
		if rootFolderID != "" {
			in.FolderID = strPtr(rootFolderID)
		}
		c, err := db.CreateConnection(in)
		if err != nil {
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("create %s: %v", e.Alias, err))
			continue
		}
		listed()
		sum.ConnectionsCreated++
		ids[e.Alias], created[e.Alias] = c.ID, true
		made = append(made, c.ID)
		alias(e, c.ID, ids)
		sum.AliasesMerged += len(e.AlsoKnownAs)
	}

	// The jump hosts once every connection has an id: a config may name a
	// bastion below the hosts behind it.
	unresolved := map[string]int{} // index in sum.JumpUnresolved
	var route func(e Entry, of string, depth int) (hops []carry.Hop, linked bool)
	route = func(e Entry, of string, depth int) (hops []carry.Hop, linked bool) {
		for i, h := range e.ProxyJump {
			user, host, port := splitHop(h)
			j, known := byAlias[host]
			if known && j.Alias == e.Alias {
				// "Host * / ProxyJump bastion" reaches the bastion too; ssh
				// does not jump through a host to itself.
				return nil, false
			}
			hop := carry.Hop{Host: host, User: user, Port: port}
			if known {
				hop.Host = j.host()
				sameUser := user == "" || user == j.User
				samePort := port == 0 || int(port) == j.Port || (port == 22 && j.Port == 0 && carry.Port(db, ids[host]) == 22)
				if id := ids[host]; id != "" && sameUser && samePort {
					hop.ID, hop.Name, linked = id, host, true
				} else {
					if hop.User == "" {
						hop.User = j.User
					}
					if hop.Port == 0 {
						hop.Port = uint16(j.Port)
					}
					// Written out, the first hop keeps its own way in; ssh
					// sets that of the later ones itself.
					if i == 0 && depth < 8 {
						hops, linked = route(j, of, depth+1)
					}
				}
			} else if id := before(user, host, port); id != "" {
				hop.ID, hop.Name, linked = id, host, true
				if !fromBefore[h] {
					fromBefore[h] = true
					sum.JumpExisting = append(sum.JumpExisting, h)
				}
			} else {
				n, seen := unresolved[h]
				if !seen {
					n = len(sum.JumpUnresolved)
					unresolved[h] = n
					sum.JumpUnresolved = append(sum.JumpUnresolved, carry.NotCarried{What: h})
				}
				if u := &sum.JumpUnresolved[n]; !slices.Contains(u.Hosts, of) {
					u.Hosts = append(u.Hosts, of)
				}
				// No connection, but the patterns it matches still count.
				w := cfg.Lookup(host)
				hop.Host = w.host()
				if hop.User == "" {
					hop.User = w.User
				}
				if hop.Port == 0 {
					hop.Port = uint16(w.Port)
				}
			}
			hops = append(hops, hop)
		}
		return hops, linked
	}
	for _, e := range cfg.Entries {
		if !created[e.Alias] {
			continue
		}
		if len(e.IdentFile) > 0 {
			sum.IdentityFilesNoted++
		}
		for _, path := range e.KeyPaths() {
			i := slices.IndexFunc(sum.IdentityKeys, func(k IdentityKey) bool { return k.Path == path })
			if i < 0 {
				i = len(sum.IdentityKeys)
				sum.IdentityKeys = append(sum.IdentityKeys, IdentityKey{Path: path})
			}
			if k := &sum.IdentityKeys[i]; !slices.Contains(k.ConnectionIDs, ids[e.Alias]) {
				k.ConnectionIDs, k.Hosts = append(k.ConnectionIDs, ids[e.Alias]), append(k.Hosts, e.Alias)
			}
		}
		for _, l := range e.OtherLines {
			if k := firstWord(l); minor[strings.ToLower(k)] {
				left.AddMinor(k, e.Alias)
			} else if strings.HasSuffix(strings.ToLower(k), "forward") && !strings.EqualFold(k, "ForwardAgent") || strings.EqualFold(k, "ProxyCommand") {
				// Which one it is matters, not only that there was one.
				left.Add(l, e.Alias)
			} else {
				left.Add(k, e.Alias)
			}
		}
		hops, linked := route(e, e.Alias, 0)
		if len(hops) > 0 {
			o := e.overrides()
			o.JumpHost = carry.Chain(hops)
			listed := folder.Trim(e.Alias, &o, carry.HopNames(hops))
			if err := carry.SetRoute(db, e.Alias, ids[e.Alias], o, made); err != nil {
				return nil, err
			}
			listed()
			if linked {
				sum.JumpLinked++
			}
		}
		n, errs := carry.CreateForwards(db, ids[e.Alias], e.Forwards)
		sum.ForwardsCreated += n
		for _, m := range errs {
			sum.Warnings = append(sum.Warnings, e.Alias+": "+m)
		}
	}
	sum.NotCarried, sum.FromFolder, sum.OwnValues = left.List(), folder.Left(), folder.Own()
	return sum, nil
}

func (e Entry) host() string {
	if e.HostName != "" {
		return e.HostName
	}
	return e.Alias
}

// Host is the address ssh would dial.
func (e Entry) Host() string { return e.host() }

// Direct: the config says that no jump host is used (ProxyJump none), which is
// more than saying nothing about one.
func (e Entry) Direct() bool {
	return e.proxySet && len(e.ProxyJump) == 0 && !slices.ContainsFunc(e.OtherLines, func(l string) bool { return strings.EqualFold(firstWord(l), "ProxyCommand") })
}

// Overrides is what the host sets for itself, jump hosts left out.
func (e Entry) Overrides() store.InheritableSettings { return e.overrides() }

// KeyPaths are the host's key files with its own values filled in, for every
// name it has.
func (e *Entry) KeyPaths() []string {
	var out []string
	for _, name := range append([]string{e.Alias}, e.AlsoKnownAs...) {
		for _, f := range e.IdentFile {
			if strings.EqualFold(f, "none") {
				continue
			}
			if f = e.keyPath(f, name); !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// KeyFromHost: the path of the first key is made from the host's own values
// (%h, %r), so it is no path for another host.
func (e *Entry) KeyFromHost() bool {
	for _, f := range e.IdentFile {
		if strings.EqualFold(f, "none") {
			continue
		}
		for i := 0; i+1 < len(f); i++ {
			if f[i] == '%' {
				if i++; strings.IndexByte("hnprkjC", f[i]) >= 0 {
					return true
				}
			}
		}
		return false
	}
	return false
}

// NotApplied are the host's settings the app has no counterpart for, without
// those that only tune the ssh program.
func (e Entry) NotApplied() []string {
	return slices.DeleteFunc(slices.Clone(e.OtherLines), func(l string) bool { return minor[strings.ToLower(firstWord(l))] })
}

// Place is where the host is written: the included file, "" for the config
// itself, and the line there, from 1. Not one in a file that is included for others.
func (p *Parsed) Place(name string) (path string, line int) {
	_, applied, _ := settle(p.blocks, name)
	for _, b := range p.blocks {
		if b.names(name, applied) {
			return b.path, b.line
		}
	}
	return "", 0
}

// Hop is a jump host as written: "[user@]host[:port]".
func Hop(s string) (user, host string, port uint16) { return splitHop(s) }

// MatchName is ssh's pattern list on a name: one matches, no negated one does.
func MatchName(patterns []string, name string) bool { return matchPatterns(patterns, name) }

func (e Entry) overrides() store.InheritableSettings {
	o := store.InheritableSettings{}
	if e.User != "" {
		o.Username = strPtr(e.User)
	}
	if e.Port > 0 {
		p := uint16(e.Port)
		o.Port = &p
	}
	if e.aliveOK {
		k := uint32(e.KeepAlive)
		o.KeepaliveInterval = &k
	}
	return o
}

// buildNotes assembles a human-readable block that records the bits we
// didn't fully translate - IdentityFile paths, any unknown directives.
// Users can copy the parts they actually need into the connection
// editor without us bypassing vault security by slurping keys.
func buildNotes(e Entry) string {
	var b strings.Builder
	if len(e.IdentFile) > 0 {
		b.WriteString("IdentityFile (not auto-imported - security):\n")
		for _, p := range e.IdentFile {
			b.WriteString("  - ")
			b.WriteString(p)
			b.WriteString("\n")
		}
	}
	if len(e.OtherLines) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Other ssh_config directives:\n")
		for _, l := range e.OtherLines {
			b.WriteString("  ")
			b.WriteString(l)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func strPtr(s string) *string { return &s }
