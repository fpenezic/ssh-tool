// Hosts the app adds to the user's ssh config. They go into a file of the
// app's own, which the config includes; of the config itself only that one
// Include line is written, once and after the user agreed to it.
package inventory

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"ssh-tool/internal/importer/carry"
	"ssh-tool/internal/importer/sshconfig"
)

// OwnSSHConfig is the file that holds the hosts added in the app.
const OwnSSHConfig = "~/.ssh/config.d/ssh-tool"

// OwnSSHInclude is the line that makes ssh read it.
const OwnSSHInclude = "Include " + OwnSSHConfig

const ownSSHHeader = "# Hosts added in ssh-tool. The app changes only what it shows in the host's form."

// SSHConfigWrite is the outcome of SaveSSHConfigHost.
type SSHConfigWrite struct {
	// NeedsInclude: nothing was written, the config does not read the app's
	// file yet, or reads it too late for the host's settings to count.
	NeedsInclude bool   `json:"needs_include"`
	Include      string `json:"include"`
	Config       string `json:"config"`     // the user's file
	NewConfig    bool   `json:"new_config"` // which does not exist yet
	Backup       string `json:"backup"`     // the copy made of it, if it was changed
	// Hidden: the folder's own host pattern leaves the host out.
	Hidden bool `json:"hidden"`
	// EntryID is the host's row, "" when the folder does not show it.
	EntryID string `json:"entry_id"`
}

// ownMu keeps two saves from working on the same text.
var ownMu sync.Mutex

type sshConfigFiles struct{ home, config, own string }

func sshConfigPaths(cfg map[string]any) (sshConfigFiles, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return sshConfigFiles{}, fmt.Errorf("ssh config: home folder: %w", err)
	}
	path, _ := cfg["path"].(string)
	if path = strings.TrimSpace(path); path == "" {
		path = DefaultSSHConfig
	}
	path = expandHome(path, home)
	if !filepath.IsAbs(path) {
		return sshConfigFiles{}, fmt.Errorf("ssh config: %q is not a full path", path)
	}
	if err := carry.OnShare(path, home); err != nil {
		return sshConfigFiles{}, fmt.Errorf("ssh config: %w", err)
	}
	f := sshConfigFiles{home: home, config: filepath.Clean(path), own: expandHome(OwnSSHConfig, home)}
	if f.known(f.config, nil) == f.own { // a link to it
		f.config = f.own
	}
	return f, nil
}

// readRaw is a file's text as it is, "" when there is none.
func readRaw(path string) (text string, exists bool, err error) {
	budget := maxSSHConfig
	b, err := readConfigFile(path, &budget)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			return "", false, fmt.Errorf("%s is a link to a file that does not exist", path)
		}
		return "", false, nil
	}
	return string(b), err == nil, err
}

// ReadSSHConfigHost is a host of the app's own file as written there.
func ReadSSHConfigHost(cfg map[string]any, name string) (*sshconfig.HostLines, error) {
	f, err := sshConfigPaths(cfg)
	if err != nil {
		return nil, err
	}
	text, _, err := readRaw(f.own)
	if err != nil {
		return nil, err
	}
	h, ok := sshconfig.ReadHost(text, name)
	if !ok {
		return nil, notOwn(name, f)
	}
	return &h, nil
}

func notOwn(name string, f sshConfigFiles) error {
	return fmt.Errorf("%s is not in %s, so it can only be changed where it is written", name, f.own)
}

// SaveSSHConfigHost adds a host, or changes one the app added: was is then what
// the user had before them, and a host changed since is left alone. When the
// user's config has to change for it, it writes only if includeIn is that very
// file, the one the user agreed to. others are the configurations of further
// folders on an ssh config, which may read the app's file too.
func SaveSSHConfigHost(cfg map[string]any, h sshconfig.HostLines, was *sshconfig.HostLines, includeIn string, others []map[string]any) (*SSHConfigWrite, error) {
	h, err := h.Clean()
	if err != nil {
		return nil, err
	}
	f, err := sshConfigPaths(cfg)
	if err != nil {
		return nil, err
	}
	ownMu.Lock()
	defer ownMu.Unlock()

	ownWas, _, err := readRaw(f.own)
	if err != nil {
		return nil, err
	}
	own := ownWas
	config, exists, err := readRaw(f.config)
	if err != nil {
		return nil, err
	}
	if was != nil {
		if now, has := sshconfig.ReadHost(own, h.Name); !has {
			return nil, notOwn(h.Name, f)
		} else if now != *was {
			return nil, fmt.Errorf("%s was changed in %s meanwhile; open it again", h.Name, f.own)
		}
	} else {
		p, _, err := f.parse(map[string]string{f.config: config})
		if err != nil {
			return nil, err
		}
		if entryOf(p, h.Name) != nil {
			return nil, fmt.Errorf("%s is already in %s or in a file it includes", h.Name, f.config)
		}
		if sshconfig.OwnHosts(own)[h.Name] {
			// Another config may read it from there.
			return nil, fmt.Errorf("%s is already in %s, which %s does not read. To read it, put this line at its top: %s", h.Name, f.own, f.config, OwnSSHInclude)
		}
	}
	if own == "" {
		own = ownSSHHeader + "\n"
	}
	own = sshconfig.SetHost(own, h)
	for _, o := range append([]map[string]any{{}}, others...) {
		if err := f.clash(o, h.Name, was != nil, ownWas, own); err != nil {
			return nil, err
		}
	}

	// Read the outcome before it is written: the host has to be there, with
	// the values asked for.
	check := func(config string) (*sshconfig.Parsed, string, error) {
		texts := map[string]string{f.config: config}
		texts[f.own] = own // last: the folder may be on this very file
		p, _, err := f.parse(texts)
		if err != nil {
			return nil, "", err
		}
		wrong := differs(entryOf(p, h.Name), h)
		if wrong == "" && slices.ContainsFunc(p.Possible(h.Name), func(e sshconfig.Entry) bool { return differs(&e, h) != "" }) {
			wrong = undecided // a block nobody can judge would set it before
		}
		if wrong == "" {
			if err = checkWay(p, h.Name); err == nil && was != nil { // a new host nobody goes through yet
				var before *sshconfig.Parsed
				if before, _, err = f.parse(map[string]string{f.config: config, f.own: ownWas}); err == nil {
					err = newLoop(before, p)
				}
			}
		}
		return p, wrong, err
	}
	out := &SSHConfigWrite{Include: OwnSSHInclude, Config: f.config, NewConfig: !exists}
	pattern, _ := cfg["host_pattern"].(string)
	out.Hidden = !hostFilter(pattern)([]string{h.Name})
	now, wrong, err := check(config)
	if err != nil {
		return nil, err
	}
	if wrong != "" {
		with := withInclude(config)
		then, again, err := check(with)
		if err != nil {
			return nil, err
		} else if again == undecided {
			return nil, fmt.Errorf("a Match block in %s stands before %s, and it cannot be told whether it applies; move it to the end", f.own, h.Name)
		} else if again != "" {
			return nil, fmt.Errorf("%s sets another %s for %s; change it there", f.own, again, h.Name)
		}
		// The file may hold hosts added for another config.
		names, all := usedNames(now)
		if !all {
			return nil, fmt.Errorf("the jump hosts in %s do not come to an end", f.config)
		}
		texts := map[string]string{f.config: config}
		texts[f.own] = ""
		without, _, err := f.parse(texts)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if name != h.Name && !sameFor(now, then, name, entryOf(now, name) != nil && entryOf(without, name) == nil) {
				return nil, fmt.Errorf("%s has settings for %s too, and they would replace those in %s. Remove or rename one of the two first", f.own, name, f.config)
			}
		}
		if includeIn != f.config {
			out.NeedsInclude = true
			return out, nil
		}
		// First, as a line about a file that is not there does no harm.
		if out.Backup, err = changeConfig(f.config, config, with, exists); err != nil {
			return nil, fmt.Errorf("%s could not be changed (%w). Put this line at its top yourself, then save again: %s", f.config, err, OwnSSHInclude)
		}
	}
	if err := writeConfigFile(f.own, ownWas, own); err != nil {
		if wrong != "" {
			err = errors.Join(err, undoConfig(f.config, config, withInclude(config), out.Backup))
		}
		return nil, err
	}
	return out, nil
}

// RemoveSSHConfigHost takes out a host the app added.
func RemoveSSHConfigHost(cfg map[string]any, name string) error {
	f, err := sshConfigPaths(cfg)
	if err != nil {
		return err
	}
	ownMu.Lock()
	defer ownMu.Unlock()
	own, _, err := readRaw(f.own)
	if err != nil {
		return err
	}
	if _, ok := sshconfig.ReadHost(own, name); !ok {
		return notOwn(name, f)
	}
	return writeConfigFile(f.own, own, sshconfig.RemoveHost(own, name))
}

func entryOf(p *sshconfig.Parsed, name string) *sshconfig.Entry {
	for i, e := range p.Entries {
		if e.Alias == name {
			return &p.Entries[i]
		}
		for _, n := range e.AlsoKnownAs {
			if n == name {
				return &p.Entries[i]
			}
		}
	}
	return nil
}

const undecided = "Match"

// maxHops is more than any real chain; ProxyJump jump-%h never ends.
const maxHops = 16

// checkWay refuses jump hosts that do not come to an end. ssh starts itself
// again for every hop; only the first of a list still follows its own way.
func checkWay(p *sshconfig.Parsed, name string) error {
	way := []string{name}
	for at := name; ; {
		hops := p.Lookup(at).ProxyJump
		if len(hops) == 0 {
			return nil
		}
		_, at, _ = sshconfig.Hop(hops[0])
		circle := slices.Contains(way, at)
		if way = append(way, at); circle {
			return fmt.Errorf("the jump hosts go in a circle: %s. Jump host \"none\" makes one of them direct", strings.Join(way, " -> "))
		}
		if len(way) > maxHops || len(at) > maxHostName {
			return fmt.Errorf("the jump hosts do not come to an end: %.200s ...", strings.Join(way, " -> "))
		}
	}
}

// sameWay: ssh would do the same for both. A file that is read twice lists its
// settings twice, and one that is read earlier lists them earlier. Order counts
// for the keys, which are tried one by one, and for forwards, where the first
// gets a port that two of them ask for; moved: that may have changed, too.
func sameWay(a, b *sshconfig.Entry, moved bool) bool {
	x, y := *a, *b
	for _, e := range []*sshconfig.Entry{&x, &y} {
		e.IdentFile, e.Forwards, e.OtherLines = once(e.IdentFile), once(e.Forwards), once(e.OtherLines)
	}
	if !sameSet(x.IdentFile, y.IdentFile) || !sameSet(x.Forwards, y.Forwards) || !sameSet(x.OtherLines, y.OtherLines) {
		return false
	}
	if !moved && !samePorts(x.Forwards, y.Forwards) {
		return false
	}
	if y.Forwards, y.OtherLines = x.Forwards, x.OtherLines; moved {
		y.IdentFile = x.IdentFile
	}
	return reflect.DeepEqual(x, y)
}

// samePorts: of the forwards that ask for the same port, the same one comes
// first. Both lists have the same forwards.
func samePorts(a, b []carry.Forward) bool {
	every := func(s string) bool { return s == "0.0.0.0" || s == "::" }
	for i, f := range a {
		for _, g := range a[i+1:] {
			if f.LocalPort == g.LocalPort && (f.Kind == "remote") == (g.Kind == "remote") &&
				(f.LocalAddr == g.LocalAddr || every(f.LocalAddr) || every(g.LocalAddr)) &&
				slices.Index(b, f) > slices.Index(b, g) {
				return false
			}
		}
	}
	return true
}

func once[T any](l []T) []T {
	var out []T
	for _, v := range l {
		if !has(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func has[T any](l []T, v T) bool {
	return slices.ContainsFunc(l, func(o T) bool { return reflect.DeepEqual(o, v) })
}

// sameSet is about lists without repeats.
func sameSet[T any](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(v T) bool { return !has(b, v) })
}

// sameFor: name is reached as before, also when a Match block nobody can judge
// does apply. A host that is only in the app's file may get its key
// tried before the others.
func sameFor(before, after *sshconfig.Parsed, name string, own bool) bool {
	was := before.Lookup(name)
	if !sameWay(was, after.Lookup(name), own) {
		return false
	}
	might := append(before.Possible(name), *was)
	return !slices.ContainsFunc(after.Possible(name), func(e sshconfig.Entry) bool {
		return !slices.ContainsFunc(might, func(o sshconfig.Entry) bool { return sameWay(&o, &e, own) })
	})
}

// maxJumpNames is far above the jump hosts any config leads to; a pattern with
// "ProxyJump a-%h,b-%h" makes new names at every step. They get longer as well,
// "%h.%h" twice as long each time, and maxHostName is the longest there is.
const (
	maxJumpNames = 4096
	maxHostName  = 255
)

// usedNames are the hosts of a config and the jump hosts on their way, also
// those that only a pattern describes. The hosts come first, then what is
// nearest to them. all is false when there was no end to the jump hosts.
func usedNames(p *sshconfig.Parsed) (out []string, all bool) {
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, e := range p.Entries {
		for _, n := range append([]string{e.Alias}, e.AlsoKnownAs...) {
			add(n)
		}
	}
	limit := len(out) + maxJumpNames
	for i := 0; i < len(out); i++ {
		for _, hop := range p.Lookup(out[i]).ProxyJump {
			_, host, _ := sshconfig.Hop(hop)
			if len(out) >= limit || len(host) > maxHostName {
				return out, false
			}
			add(host)
		}
	}
	return out, true
}

// newLoop is an error when a host whose way came to an end before has one
// without an end after.
func newLoop(before, after *sshconfig.Parsed) error {
	names, _ := usedNames(after) // all hosts are in it in any case
	for _, n := range names {
		if err := checkWay(after, n); err != nil && checkWay(before, n) == nil {
			return err
		}
	}
	return nil
}

// clash: another config that reads the app's file has a host of this name, or
// would send one of its hosts in a circle.
func (f sshConfigFiles) clash(cfg map[string]any, name string, edit bool, own, next string) error {
	o, err := sshConfigPaths(cfg)
	if err != nil || o.config == f.config {
		return nil
	}
	after, read, err := o.parse(map[string]string{f.own: next})
	if err != nil || read == "" { // the folder shows the error; or it does not read the file
		return nil
	}
	before, _, err := o.parse(map[string]string{f.own: own})
	if err != nil {
		return nil
	}
	if !edit && entryOf(before, name) != nil {
		return fmt.Errorf("%s is already in %s, which reads the same file of added hosts", name, o.config)
	}
	if err := newLoop(before, after); err != nil {
		return fmt.Errorf("%s: %w", o.config, err)
	}
	return nil
}

// SSHConfigUsers are the hosts that go through another one.
type SSHConfigUsers struct {
	Hosts []string `json:"hosts"`
	// Unread are the configs that could not be looked into.
	Unread []string `json:"unread"`
}

// SSHConfigJumpUsers are the hosts of the configs whose way in leads through
// name, directly or behind other jump hosts.
func SSHConfigJumpUsers(cfgs []map[string]any, name string) SSHConfigUsers {
	out := SSHConfigUsers{Hosts: []string{}, Unread: []string{}}
	for _, cfg := range cfgs {
		f, err := sshConfigPaths(cfg)
		if err != nil {
			path, _ := cfg["path"].(string)
			out.Unread = append(out.Unread, path)
			continue
		}
		p, _, err := f.parse(nil)
		if err != nil {
			if _, exists, rerr := readRaw(f.config); (exists || rerr != nil) && !slices.Contains(out.Unread, f.config) {
				out.Unread = append(out.Unread, f.config) // one that is not there has no hosts
			}
			continue
		}
		for _, e := range p.Entries {
			if e.Alias != name && !slices.Contains(out.Hosts, e.Alias) && goesThrough(p, e.Alias, name) {
				out.Hosts = append(out.Hosts, e.Alias)
			}
		}
	}
	return out
}

// goesThrough: as in checkWay, the first jump host of a list has a way of its
// own.
func goesThrough(p *sshconfig.Parsed, from, name string) bool {
	for range maxHops {
		hops := p.Lookup(from).ProxyJump
		if len(hops) == 0 {
			return false
		}
		for _, h := range hops {
			if _, host, _ := sshconfig.Hop(h); host == name {
				return true
			}
		}
		if _, from, _ = sshconfig.Hop(hops[0]); len(from) > maxHostName {
			return false
		}
	}
	return false
}

// differs names the first setting that ssh would take from elsewhere. One
// left empty may come from anywhere.
func differs(e *sshconfig.Entry, h sshconfig.HostLines) string {
	switch {
	case e == nil:
		return "Host"
	case h.Address != "" && e.HostName != h.Address:
		return "HostName"
	case h.User != "" && e.User != h.User:
		return "User"
	case h.Port != 0 && e.Port != h.Port:
		return "Port"
	case h.Jump != "" && e.Jump() != h.Jump:
		return "ProxyJump"
	case h.Key != "" && !slices.Contains(e.IdentFile, h.Key):
		return "IdentityFile"
	}
	return ""
}

// withInclude puts the Include line first: ssh takes the first value it
// reads, and under a Host line it would count for that host only.
func withInclude(text string) string {
	bom := ""
	if rest, ok := strings.CutPrefix(text, "\ufeff"); ok {
		bom, text = "\ufeff", rest
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	head := "# Hosts added in ssh-tool" + eol + OwnSSHInclude + eol
	if text != "" {
		head += eol
	}
	return bom + head + text
}

// changeConfig writes the user's config, with a copy of the old one next to it.
func changeConfig(path, old, text string, exists bool) (backup string, err error) {
	if exists {
		// The dot: the config may lie in a folder that is included whole.
		backup = filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".before-ssh-tool-") + time.Now().Format("20060102-150405")
		b, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", fmt.Errorf("backup: %w", err)
		}
		_, err = b.WriteString(old)
		if err = errors.Join(err, b.Close()); err != nil {
			os.Remove(backup)
			return "", fmt.Errorf("backup: %w", err)
		}
	}
	if err := writeConfigFile(path, old, text); err != nil {
		if backup != "" {
			os.Remove(backup) // nothing changed
		}
		return "", err
	}
	return backup, nil
}

// undoConfig takes the Include line out again when the hosts could not be
// written: what the app's file held before would count from now on.
func undoConfig(path, old, text, backup string) error {
	if backup == "" { // there was no config
		if now, _, err := readRaw(path); err != nil || now != text {
			return errors.Join(err, fmt.Errorf("%s was changed by another program and stays as it is", path))
		}
		return os.Remove(path)
	}
	if err := writeConfigFile(path, text, old); err != nil {
		return err
	}
	return os.Remove(backup)
}

// writeConfigFile replaces a file in one step, if it still says old. A link stays one, the file it
// leads to is written; a new file and new folders are for the user only, as
// ssh wants them.
func writeConfigFile(path, old, text string) error {
	asked := path
	mode := fs.FileMode(0o600)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		if st.Mode().Perm()&0o200 == 0 {
			// The rename would go through, past the owner's wish.
			return fmt.Errorf("%s is read-only", path)
		}
		mode = st.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// The dot keeps it out of an "Include config.d/*".
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ssh-tool-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	// On Windows a scanner may hold the file open for a moment.
	for wait := 25 * time.Millisecond; ; wait *= 2 {
		// An editor may have saved in the meantime. Between this look and the
		// rename is a moment left that no file system offers to close.
		if now, _, err := readRaw(asked); err != nil {
			return err
		} else if now != old {
			return fmt.Errorf("%s was changed by another program just now; try again", asked)
		}
		if err = os.Rename(tmp.Name(), path); err == nil || wait > time.Second || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(wait)
	}
}
