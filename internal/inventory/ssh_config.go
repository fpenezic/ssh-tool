// The user's own ssh client config as an inventory.
//
// Config:
//
//	{
//	  "path": "~/.ssh/config",      // the default; ~ is this machine's home
//	  "host_pattern": "web*,!web9"  // optional, ssh's own pattern list
//	}
//
// The file is only read, Include files too (hosts added in the app:
// ssh_config_own.go). Reading it is what the importer
// does (package sshconfig), so both agree on what a config means.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"ssh-tool/internal/importer/sshconfig"
)

type SSHConfig struct{}

func (SSHConfig) Name() string { return "ssh_config" }

// DefaultSSHConfig is the file read when the folder names none.
const DefaultSSHConfig = "~/.ssh/config"

// SSHConfigHost is what a host's row carries for the connect.
type SSHConfigHost struct {
	Alias     string          `json:"alias"`
	User      string          `json:"user,omitempty"`
	Port      uint16          `json:"port,omitempty"`
	Keepalive *uint32         `json:"keepalive,omitempty"`
	Jumps     []SSHConfigJump `json:"jumps,omitempty"`  // first dialled first
	Direct    bool            `json:"direct,omitempty"` // ProxyJump none
	// Shown only: no key is read from disk by itself.
	IdentityFiles []string `json:"identity_files,omitempty"`
	KeyFromHost   bool     `json:"key_from_host,omitempty"` // no path for other hosts
	NotApplied    []string `json:"not_applied,omitempty"`
	// Own: written by the app into its own file, so it can be changed here.
	Own bool `json:"own,omitempty"`
}

// SSHConfigJump is one jump host: another host of the same folder (Alias), or
// one written out.
type SSHConfigJump struct {
	Alias string `json:"alias,omitempty"`
	Host  string `json:"host,omitempty"`
	User  string `json:"user,omitempty"`
	Port  uint16 `json:"port,omitempty"`
}

// SSHConfigHostOf reads the row's payload back, nil for another provider's.
func SSHConfigHostOf(raw []byte) *SSHConfigHost {
	var p struct {
		Host *SSHConfigHost `json:"ssh_config"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return p.Host
}

func (SSHConfig) Fetch(_ context.Context, cfg map[string]any) ([]Entry, error) {
	f, err := sshConfigPaths(cfg)
	if err != nil {
		return nil, err
	}
	parsed, own, err := f.parse(nil)
	if err != nil {
		return nil, err
	}
	pattern, _ := cfg["host_pattern"].(string)
	return sshConfigEntries(parsed, pattern, own)
}

// SSHConfigPlaceOf says where the host is written: the file and its line, as
// the files are now.
func SSHConfigPlaceOf(cfg map[string]any, name string) (path string, line int, err error) {
	f, err := sshConfigPaths(cfg)
	if err != nil {
		return "", 0, err
	}
	files := map[string]string{} // by text
	f.seen = func(p, text string) { files[text] = p }
	parsed, _, err := f.parse(nil)
	if err != nil {
		return "", 0, err
	}
	text, line := parsed.Place(name)
	if line == 0 {
		return "", 0, fmt.Errorf("%s is not in %s any more", name, f.config)
	}
	return files[text], line, nil
}

// parse reads the config with everything it includes. own is the text of the
// app's file when the config reads it. texts stand in for what is on disk, for
// a look at a change before it is made.
func (f sshConfigFiles) parse(texts map[string]string) (parsed *sshconfig.Parsed, own string, err error) {
	budget := maxSSHConfig
	read := func(path string) (string, error) {
		path = f.known(path, texts)
		t, ok := texts[path]
		if !ok {
			var err error
			if t, err = readSSHConfig(path, &budget); err != nil {
				return "", err
			}
		} else if budget -= len(t); budget < 0 {
			return "", fmt.Errorf("%s: too large for an ssh config", path)
		}
		t = strings.TrimPrefix(t, "\ufeff")
		if path == f.own {
			own = t
		}
		if f.seen != nil {
			f.seen(path, t)
		}
		return t, nil
	}
	text, err := read(f.config)
	if err != nil {
		return nil, "", fmt.Errorf("ssh config: %w", err)
	}
	var failed error
	parsed, err = sshconfig.ParseFiles(text, func(arg string) []string {
		arg, err := expandEnv(arg)
		if err != nil { // ssh warns and reads on: an include for another machine
			log.Printf("ssh config: %v", err)
			return nil
		}
		arg = expandHome(arg, f.home)
		if !filepath.IsAbs(arg) { // as in ssh, whatever file it stands in
			arg = filepath.Join(f.home, ".ssh", arg)
		}
		files, err := includeFiles(arg)
		if err != nil {
			failed = errors.Join(failed, err)
			return nil
		}
		for p := range texts { // not on disk yet
			if ok, _ := filepath.Match(filepath.Clean(arg), p); ok && !slices.Contains(files, p) {
				files = append(files, p)
				sort.Strings(files)
			}
		}
		var out []string
		for _, p := range files {
			t, err := read(p)
			if err != nil {
				// Without it hosts would vanish from the folder.
				failed = errors.Join(failed, err)
				continue
			}
			out = append(out, t)
		}
		return out
	})
	if err = errors.Join(err, failed); err != nil {
		return nil, "", fmt.Errorf("ssh config: %w", err)
	}
	return parsed, own, nil
}

// known is the name we have for a file that was reached by another one, through
// a link: a text that stands in for it, or the app's own file. A hard link is
// not that: a save replaces the file under one name, the other keeps the old.
func (f sshConfigFiles) known(path string, texts map[string]string) string {
	if _, ok := texts[path]; ok || path == f.own {
		return path
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	same := func(p string) bool { r, err := filepath.EvalSymlinks(p); return err == nil && r == real }
	if same(f.own) {
		return f.own
	}
	for p := range texts {
		if same(p) {
			return p
		}
	}
	return path
}

// includeFiles are the files of an Include path, wildcards resolved. What does
// not exist is passed over as ssh does; a place that cannot be looked into is
// an error, or its hosts would seem to be gone. filepath.Glob keeps that to
// itself, and lets a wildcard match a leading dot, which the glob of ssh does
// not (an editor's backup next to the real file).
func includeFiles(path string) ([]string, error) {
	path = filepath.Clean(path)
	if _, err := filepath.Match(path, ""); err != nil {
		return nil, fmt.Errorf("Include %s: %w", path, err)
	}
	root := filepath.VolumeName(path) + string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(path, root), string(filepath.Separator))
	found := []string{root}
	for i, part := range parts {
		var next []string
		for _, dir := range found {
			if !strings.ContainsAny(part, "*?[") {
				next = append(next, filepath.Join(dir, part))
				continue
			}
			names, err := os.ReadDir(dir)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("Include %s: %w", path, err)
			}
			for _, n := range names {
				if ok, _ := filepath.Match(part, n.Name()); ok && (part[0] == '.' || n.Name()[0] != '.') {
					next = append(next, filepath.Join(dir, n.Name()))
				}
			}
		}
		// What is there, and on the way a folder.
		found = found[:0]
		for _, p := range next {
			st, err := os.Stat(p)
			if errors.Is(err, fs.ErrNotExist) || err == nil && st.IsDir() == (i == len(parts)-1) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("Include %s: %w", path, err)
			}
			found = append(found, p)
		}
	}
	sort.Strings(found)
	return found, nil
}

// maxSSHConfig is far above any config, all its files together.
const maxSSHConfig = 4 << 20

func readSSHConfig(path string, budget *int) (string, error) {
	b, err := readConfigFile(path, budget)
	return strings.TrimPrefix(string(b), "\ufeff"), err
}

func readConfigFile(path string, budget *int) ([]byte, error) {
	// Before the open: that would wait forever on a pipe.
	if st, err := os.Stat(path); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(*budget)+1))
	if err != nil {
		return nil, err
	}
	if *budget -= len(b); *budget < 0 {
		return nil, fmt.Errorf("%s: too large for an ssh config", path)
	}
	return b, nil
}

// expandEnv fills in ${NAME}, the one form ssh knows.
func expandEnv(s string) (string, error) {
	var missing error
	out := envRef.ReplaceAllStringFunc(s, func(ref string) string {
		v, ok := os.LookupEnv(ref[2 : len(ref)-1])
		if !ok {
			missing = fmt.Errorf("Include %s: %s is not set", s, ref)
		}
		return v
	})
	return out, missing
}

var envRef = regexp.MustCompile(`\$\{[^{}]+\}`)

func expandHome(path, home string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, path[1:])
	}
	return path
}

func sshConfigEntries(parsed *sshconfig.Parsed, pattern, own string) ([]Entry, error) {
	byName := map[string]*sshconfig.Entry{}
	shown := map[string]bool{}
	match := hostFilter(pattern)
	for i := range parsed.Entries {
		e := &parsed.Entries[i]
		names := append([]string{e.Alias}, e.AlsoKnownAs...)
		shown[e.Alias] = match(names)
		for _, n := range names {
			byName[n] = e
		}
	}
	// Match blocks nobody could decide, by host.
	undecided := map[string][]string{}
	for _, l := range parsed.Left {
		for _, h := range l.Hosts {
			undecided[h] = append(undecided[h], l.What)
		}
	}

	port := func(e *sshconfig.Entry) int {
		if e.Port == 0 {
			return 22
		}
		return e.Port
	}
	// via: the hosts whose own way in is being worked out.
	var route func(e *sshconfig.Entry, via ...string) []SSHConfigJump
	route = func(e *sshconfig.Entry, via ...string) []SSHConfigJump {
		via = append(via, e.Alias)
		var hops []SSHConfigJump
		for i, h := range e.ProxyJump {
			user, host, at := sshconfig.Hop(h)
			if len(host) > maxHostName { // "ProxyJump %h.%h" doubles it at every step
				// Not left out: the host would be dialled without it.
				hops = append(hops, SSHConfigJump{Host: host, User: user, Port: at})
				continue
			}
			j := byName[host]
			if j == nil {
				j = parsed.Lookup(host)
			}
			if slices.Contains(via, j.Alias) {
				// "Host * / ProxyJump bastion" reaches the bastion too. It
				// needs what comes before itself, no more.
				return hops
			}
			if (user == "" || user == j.User) && (at == 0 || int(at) == port(j)) && shown[j.Alias] {
				hops = append(hops, SSHConfigJump{Alias: j.Alias})
				continue
			}
			hop := SSHConfigJump{Host: j.Host(), User: user, Port: at}
			if hop.User == "" {
				hop.User = j.User
			}
			if hop.Port == 0 {
				hop.Port = uint16(j.Port)
			}
			// Written out, the first hop keeps its own way in; ssh sets that
			// of the later ones itself.
			if i == 0 && len(via) < 8 {
				hops = append(hops, route(j, via...)...)
			}
			hops = append(hops, hop)
		}
		return hops
	}

	owned := sshconfig.OwnHosts(own)
	out := make([]Entry, 0, len(parsed.Entries))
	for i := range parsed.Entries {
		e := &parsed.Entries[i]
		if !shown[e.Alias] {
			continue
		}
		o := e.Overrides()
		h := SSHConfigHost{
			Alias: e.Alias, User: e.User, Port: uint16(e.Port), Keepalive: o.KeepaliveInterval,
			Jumps: route(e), Direct: e.Direct(),
			IdentityFiles: e.KeyPaths(), KeyFromHost: e.KeyFromHost(), NotApplied: append(e.NotApplied(), undecided[e.Alias]...),
		}
		h.Own = owned[e.Alias]
		if n := len(e.Forwards); n > 0 {
			h.NotApplied = append(h.NotApplied, fmt.Sprintf("port forwards: %d", n))
		}
		raw, err := json.Marshal(map[string]any{"ssh_config": h})
		if err != nil {
			return nil, err
		}
		out = append(out, Entry{
			ExternalID: e.Alias, Name: e.Alias, Hostname: e.Host(), Kind: KindServer,
			Tags: append([]string{}, e.AlsoKnownAs...), Raw: raw,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// hostFilter reads a pattern list; one of exclusions only is about all others.
// A host is out when one of its names is excluded, in when one is listed.
func hostFilter(list string) func(names []string) bool {
	var in, out []string
	for _, p := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if not, ok := strings.CutPrefix(p, "!"); ok {
			out = append(out, not)
		} else {
			in = append(in, p)
		}
	}
	if len(in) == 0 {
		in = []string{"*"}
	}
	return func(names []string) bool {
		hit := func(ps []string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return sshconfig.MatchName(ps, n) })
		}
		return !hit(out) && hit(in)
	}
}
