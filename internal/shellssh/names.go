package shellssh

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"ssh-tool/internal/shellssh/client"
)

// Entry is a connection the local shell may reach.
type Entry struct {
	ID      string
	Name    string
	Folders []string // outermost first
	// Given: somebody else may choose the name (an inventory, a catalog).
	// Address is where such an entry leads.
	// GivenFolders of its folders, the innermost ones, are named by them too.
	Given        bool
	GivenFolders int
	Address      string
	// Source is the inventory it is from, "" for none. Picked: the user let in
	// this very host. Of two with one name there it then has the name, though
	// the other is left out. One that is just in the list does not get it: a new
	// machine must not step into the place of the one that was left out.
	Source string
	Picked bool
	// OwnGit: git@<Address> is not for the app. A git server knows the user by
	// a key on this computer, while the login here is that of the machine.
	// Only for the address itself: any other name is known to nobody else.
	OwnGit bool
	// Why it is left out of the local shell; "" for one that may be used.
	// Goes after its name: "app1 <Why>".
	Why string
}

// AtAddress: the entry's address is one of the names it can be typed by.
func (e Entry) AtAddress() bool {
	return e.Address != "" && slices.ContainsFunc(append(aliases(e), loose(e.Name)), func(a string) bool { return strings.EqualFold(a, e.Address) })
}

// usable splits off the entries that are left out.
func usable(all []Entry) (in, out []Entry) {
	for _, e := range all {
		if e.Why == "" {
			in = append(in, e)
		} else {
			out = append(out, e)
		}
	}
	return in, out
}

// names maps what is typed (lower case) to the connections it can mean.
type names struct {
	ids      map[string][]string
	entries  map[string]Entry
	patterns []string          // the same for the config, sorted
	out      map[string]string // names that are left out, with the reason
	ownGit   []string          // patterns that git@ does not go to the app with, sorted
	kept     map[string]string // the names of left out entries, with their Source ("" for several): no given one gets them but a picked one from there
}

// aliasMax is the longest DNS name. For one name of 1023 bytes ssh gives up on
// the whole list it is in, and with that on the user's own config.
const aliasMax = 255

// takes: e may have the name. Whoever names a host elsewhere must not decide
// where github.com, 10.1.2.3 or a name that is left out leads here: such a name
// counts only when it is the entry's address, and with a folder the user named.
// bare: there is none in it.
func (n *names) takes(e Entry, name string, bare bool) bool {
	if name == "" || len(name) > aliasMax {
		return false
	}
	if !e.Given {
		return true
	}
	if from, ok := n.kept[strings.ToLower(name)]; ok && (from == "" || from != e.Source || !e.Picked) {
		return false
	}
	return !bare || !strings.Contains(name, ".") && asAddress(name) == "" || strings.EqualFold(name, e.Address)
}

// givenParts is how many folder names at the front of an alias others chose.
func (e Entry) givenParts() int {
	k := 0
	for i := len(e.Folders) - 1; i >= max(0, len(e.Folders)-e.GivenFolders); i-- {
		if slug(e.Folders[i]) != "" { // others are not in an alias
			k++
		}
	}
	return k
}

// aliases are those of the entry that it may have.
func (n *names) aliases(e Entry) []string {
	var out []string
	for i, a := range aliases(e) {
		if n.takes(e, a, i <= e.givenParts()) {
			out = append(out, a)
		}
	}
	return out
}

// leaveOut notes the names of the entries that are left out. ssh treats them
// as if the tree did not have them (the user's own config may), and only when
// it does not know them either is the reason given.
func (n *names) leaveOut(entries []Entry) {
	for _, e := range entries {
		for _, a := range append(aliases(e), loose(e.Name)) {
			a = strings.ToLower(a)
			if a != "" && len(a) <= aliasMax && len(n.ids[a]) == 0 && n.out[a] == "" && asAddress(a) == "" {
				n.out[a] = e.Why
			}
		}
	}
}

// outNames are the names that are left out, sorted.
func (n *names) outNames() []string { return slices.Sorted(maps.Keys(n.out)) }

// slug is a name as it can be typed after ssh: letters, digits, "._-";
// anything else becomes a dash.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range s {
		if r == '.' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	return strings.Trim(b.String(), ".")
}

// aliases of an entry: its name, then with each folder above it, nearest
// first: app1, app1.alder, app1.alder.customers. A dot and not a slash: scp
// takes "alder/app1:/tmp" for a file here.
func aliases(e Entry) []string {
	n := slug(e.Name)
	if n == "" {
		return nil
	}
	out := []string{n}
	for i := len(e.Folders) - 1; i >= 0; i-- {
		f := slug(e.Folders[i])
		if f == "" {
			continue
		}
		n += "." + f
		out = append(out, n)
	}
	return out
}

// asAddress is what ssh makes of a name that is a number or a short address:
// 123 is 0.0.0.123 and 10.1 is 10.0.0.1. "" for a real name.
func asAddress(s string) string {
	parts := strings.Split(s, ".")
	if len(parts) > 4 {
		return ""
	}
	var ip uint64
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 0, 32)
		bits := 8
		if i == len(parts)-1 {
			bits = 8 * (5 - len(parts))
		}
		if err != nil || strings.ContainsRune(p, '_') || v >= 1<<bits {
			return ""
		}
		ip = ip<<bits | v
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}).String()
}

// loose is the name with a dash for each sign that is none: "db - old" is
// db-old, and whoever types db---old means it too.
func loose(s string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if r == '.' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '-'
	}, s), "-.")
}

func buildNames(all []Entry) *names {
	entries, out := usable(all)
	n := &names{ids: map[string][]string{}, entries: map[string]Entry{}, out: map[string]string{}, kept: map[string]string{}}
	for _, e := range out {
		for _, a := range append(aliases(e), loose(e.Name)) {
			a = strings.ToLower(a)
			if from, ok := n.kept[a]; ok && from != e.Source {
				n.kept[a] = ""
			} else {
				n.kept[a] = e.Source
			}
		}
	}
	defer func() { n.leaveOut(out); n.notTaken(entries) }()
	seen := map[string]bool{}
	for _, e := range entries {
		n.entries[e.ID] = e
		all := n.aliases(e)
		if l := loose(e.Name); l != slug(e.Name) && n.takes(e, l, true) {
			all = append(all, l)
		}
		for _, a := range all {
			low := strings.ToLower(a)
			if ids := n.ids[low]; len(ids) == 0 || ids[len(ids)-1] != e.ID {
				n.ids[low] = append(ids, e.ID)
			}
			// ssh writes a number out as an address before it asks for it.
			if ip := asAddress(low); ip != "" && ip != low && !slices.Contains(n.ids[ip], e.ID) {
				n.ids[ip] = append(n.ids[ip], e.ID)
			}
			if !seen[low] {
				seen[low] = true
				n.patterns = append(n.patterns, low)
			}
		}
	}
	// Two with one name of which one has no folder more to add (db, and db in
	// Alder): a dot at the end says that the name is complete, as in DNS.
	for _, e := range entries {
		all := n.aliases(e)
		if len(all) == 0 || n.one(all) != "" {
			continue
		}
		full := strings.ToLower(all[len(all)-1]) + "."
		n.ids[full] = append(n.ids[full], e.ID)
		if !seen[full] {
			seen[full] = true
			n.patterns = append(n.patterns, full)
		}
	}
	sort.Strings(n.patterns)
	for _, p := range n.patterns {
		if !slices.ContainsFunc(n.ids[p], func(id string) bool {
			e := n.entries[id]
			return !e.OwnGit || !strings.EqualFold(p, e.Address)
		}) {
			n.ownGit = append(n.ownGit, p)
		}
	}
	return n
}

// notTaken notes the names given entries did not get, with what to type.
func (n *names) notTaken(entries []Entry) {
	for _, e := range entries {
		a := strings.ToLower(slug(e.Name))
		if !e.Given || a == "" || len(a) > aliasMax || n.takes(e, a, true) || len(n.ids[a]) > 0 || n.out[a] != "" || asAddress(a) != "" {
			continue
		}
		if t := n.one(n.aliases(e)); t != "" {
			n.out[a] = "is a name from an inventory or a catalog. For that host type " + t + "."
		}
	}
}

// one is the shortest of the names that means a single entry, "" for none.
func (n *names) one(all []string) string {
	for _, a := range all {
		a = strings.ToLower(a)
		asked := a
		if ip := asAddress(a); ip != "" {
			asked = ip // what ssh makes of it
		}
		if len(n.ids[a]) == 1 && len(n.ids[asked]) == 1 {
			return a
		}
	}
	return ""
}

// find gives the connection a typed name stands for.
func (n *names) find(host string) (Entry, error) {
	ids := n.ids[strings.ToLower(host)]
	switch len(ids) {
	case 0:
		return Entry{}, fmt.Errorf("%s is no longer in the tree, or not switched on for the local shell", host)
	case 1:
		return n.entries[ids[0]], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d connections are called %s. Use one of:", len(ids), host)
	for _, id := range ids {
		b.WriteString("\n  " + n.unique(n.entries[id]))
	}
	return Entry{}, fmt.Errorf("%s", b.String())
}

// unique is what to type for this entry and no other.
func (n *names) unique(e Entry) string {
	all := n.aliases(e)
	if len(all) == 0 { // found by loose only
		return strings.ToLower(loose(e.Name)) + "   (another one has this name: rename one)"
	}
	full := strings.ToLower(all[len(all)-1]) + "."
	if a := n.one(append(all, full)); a != "" {
		return a
	}
	return full + "   (another one has the same name in the same folder: rename one)"
}

// gitUser is who git servers have everybody sign in as.
const gitUser = "git"

// lineMax keeps a line of the config within what OpenSSH up to 7.7 reads (4096
// bytes), which Windows Server 2019 has.
const lineMax = 3500

// lines splits patterns so that each part fits on a line.
func lines(patterns []string) [][]string {
	out, size := [][]string{nil}, 0
	for _, p := range patterns {
		if size += len(p) + 2; size > lineMax && len(out[len(out)-1]) > 0 {
			out, size = append(out, nil), len(p)+2
		}
		out[len(out)-1] = append(out[len(out)-1], p)
	}
	return out
}

// offer is what the Tab key shows: for each entry the name that means it.
func (n *names) offer() []string {
	var out []string
	for _, e := range n.entries {
		if all := n.aliases(e); len(all) > 0 {
			if a := n.one(append(all, strings.ToLower(all[len(all)-1])+".")); a != "" {
				out = append(out, a)
			}
		}
	}
	sort.Strings(out)
	return out
}

// NameFor is what to type for the entry with this id, "" when it is not among
// them.
func NameFor(entries []Entry, id string) string {
	n := buildNames(entries)
	e, ok := n.entries[id]
	if !ok || len(n.aliases(e)) == 0 {
		return ""
	}
	return n.unique(e)
}

// configFor is the ssh config of the local shell. The names of the tree go to
// the app; everything else goes on to the user's own config, whose "Host *"
// must not reach the tree's names. proxy is the ProxyCommand up to the name,
// knownHosts "" for a shell whose paths are not known here (WSL)
// or a path ssh cannot be given.
//
// Match originalhost and not Host: with "Match final" somewhere in the user's
// config ssh reads it all twice, the second time with the HostName a name stands
// for, which may be a name of the tree. It also takes upper for lower case.
//
// "None of these names" is one line in ssh. With part it is spread over files
// that include each other: part(n) is the path of the n-th, and more holds
// their content. nil leaves it on one line.
//
// ownGit are those of the patterns that are left to the user's config when the
// user typed is git.
func configFor(patterns, ownGit []string, proxy, knownHosts string, includes []string, part func(int) string) (conf string, more []string) {
	const deepest = 14 // ssh follows 16
	var b strings.Builder
	b.WriteString("# Written by ssh-tool for its local shell. Changes here are lost.\n")
	ours := func(names []string, user string) {
		if len(names) == 0 {
			return
		}
		b.WriteString("Match originalhost " + strings.Join(names, ",") + user + "\n")
		b.WriteString("  ProxyCommand " + proxy + " %h %p\n")
		b.WriteString("  Port " + strconv.Itoa(defaultPort) + "\n")
		b.WriteString("  User " + defaultUser + "\n")
		b.WriteString("  HostKeyAlias " + hostKeyAlias + "\n")
		if knownHosts != "" {
			b.WriteString("  UserKnownHostsFile " + quote(knownHosts) + "\n  StrictHostKeyChecking yes\n")
		} else {
			// The other end is the app over a pipe only this user can open;
			// the servers' own keys are checked by the app.
			b.WriteString("  UserKnownHostsFile /dev/null\n  StrictHostKeyChecking no\n  LogLevel ERROR\n")
		}
		b.WriteString("  PubkeyAuthentication no\n  PasswordAuthentication no\n")
	}
	for _, names := range lines(slices.DeleteFunc(slices.Clone(patterns), func(p string) bool { return slices.Contains(ownGit, p) })) {
		ours(names, "")
	}
	for _, names := range lines(ownGit) {
		ours(names, " user *,!"+gitUser)
	}
	for _, names := range lines(ownGit) {
		if len(names) > 0 {
			b.WriteString("Match originalhost " + strings.Join(names, ",") + " user " + gitUser + "\n")
			for _, i := range includes {
				b.WriteString("  Include " + quote(i) + "\n")
			}
		}
	}
	parts := lines(patterns)
	if part == nil || len(parts) > deepest {
		parts = [][]string{patterns}
	}
	for n, names := range parts {
		if n > 0 {
			more = append(more, "")
			if n == 1 {
				b.WriteString("  Include " + quote(part(1)) + "\n")
			}
		}
		text := "Match originalhost *"
		for _, p := range names {
			text += ",!" + p
		}
		text += "\n"
		if n == len(parts)-1 {
			for _, i := range includes {
				text += "  Include " + quote(i) + "\n"
			}
		} else if n > 0 {
			text += "  Include " + quote(part(n+1)) + "\n"
		}
		if n == 0 {
			b.WriteString(text)
		} else {
			more[n-1] = text
		}
	}
	return b.String(), more
}

// leftOutFor is the end of the config: ssh asks our script about a name that is
// left out, which says why when nothing else knows it (client.LeftOut). What
// ssh does with the name stays the same. By the name of the script, on PATH:
// old versions of ssh take no quotes inside of quotes.
func leftOutFor(names []string) string {
	var b strings.Builder
	for _, part := range lines(names) {
		if len(part) > 0 {
			b.WriteString("Match originalhost " + strings.Join(part, ",") + " exec \"command -v " + client.LeftOut + " >/dev/null 2>&1 && " + client.LeftOut + " %n\"\n")
		}
	}
	return b.String()
}

func quote(p string) string { return `"` + p + `"` }
