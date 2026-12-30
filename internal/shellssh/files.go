package shellssh

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"ssh-tool/internal/shellssh/client"
)

// The build puts the helper program (cmd/ssh-tool-shell) here; without it only
// the README is.
//
//go:embed helper
var helperFS embed.FS

// files are what the shells use, in a directory of this user's profile that
// stays: a new .exe is looked at by the virus scanner on its first start,
// which takes seconds, so they are written once per version.
type files struct {
	dir      string
	fallback string // the app itself, as the way to the app
	helper   string // set by install
	bins     string
	last     map[string]string
}

const onWindows = runtime.GOOS == "windows"

func (f *files) bin() string    { return f.bins }
func (f *files) config() string { return filepath.Join(f.dir, "config") }
func (f *files) wsl() string    { return filepath.Join(f.dir, "wsl") }
func (f *files) rc() string     { return filepath.Join(f.dir, "rc") }
func (f *files) known() string  { return filepath.Join(f.dir, "known_hosts") }

func helperBytes() []byte {
	name := "helper/ssh-tool-shell"
	if onWindows {
		name += ".exe"
	}
	b, _ := helperFS.ReadFile(name)
	return b
}

func (f *files) install() error {
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(f.dir, 0o700); err != nil {
		return err
	}
	f.last = map[string]string{}
	b := helperBytes()
	if len(b) == 0 {
		if onWindows {
			return errNoHelper
		}
		f.helper = f.fallback
		f.bins = filepath.Join(f.dir, "bin")
	} else {
		sum := sha256.Sum256(b)
		f.bins = filepath.Join(f.dir, "bin-"+hex.EncodeToString(sum[:4]))
		f.helper = filepath.Join(f.bins, "ssh-tool-shell")
		if onWindows {
			f.helper += ".exe"
		}
	}
	if err := os.MkdirAll(f.bins, 0o700); err != nil {
		return err
	}
	if err := writeOnce(filepath.Join(f.bins, client.Marker), nil); err != nil {
		return err
	}
	if len(b) > 0 {
		if err := writeOnce(f.helper, b); err != nil {
			return err
		}
	}
	for _, n := range []string{"ssh", "scp", "sftp"} {
		if onWindows {
			if err := writeOnce(filepath.Join(f.bins, n+".exe"), b); err != nil {
				return err
			}
			continue
		}
		if err := writeOnce(filepath.Join(f.bins, n), []byte(shimScript(n, "$"+client.EnvConfig))); err != nil {
			return err
		}
	}
	if !onWindows {
		if err := writeOnce(filepath.Join(f.bins, client.LeftOut), []byte(leftOutScript)); err != nil {
			return err
		}
	}
	if onWindows {
		if err := f.installWSL(); err != nil {
			return err
		}
	}
	// Those of other versions, unless a shell still runs them.
	if old, err := filepath.Glob(filepath.Join(f.dir, "bin-*")); err == nil {
		for _, d := range old {
			if d != f.bins {
				_ = os.RemoveAll(d)
			}
		}
	}
	return f.installRC()
}

// writeOnce leaves a file alone that is as it should be.
func writeOnce(path string, b []byte) error {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, b) {
		return os.Chmod(path, 0o700)
	}
	return replace(path, b, 0o700)
}

// replace swaps a file in one step: ssh may be reading it.
func replace(path string, b []byte, mode os.FileMode) error {
	t, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	_, err = t.Write(b)
	if e := t.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(t.Name(), mode)
	}
	if err == nil {
		err = os.Rename(t.Name(), path)
	}
	if err != nil {
		_ = os.Remove(t.Name())
	}
	return err
}

// shimScript stands for name in the shell: the next program of that name on
// PATH, with our config. Without the config it is only that program.
func shimScript(name, config string) string {
	return `#!/bin/sh
# Written by ssh-tool for its local shell.
real=
IFS=:
for d in $PATH; do
  [ -n "$d" ] || continue
  [ -e "$d/` + client.Marker + `" ] && continue
  if [ -z "$real" ] && [ -f "$d/` + name + `" ] && [ -x "$d/` + name + `" ]; then real="$d/` + name + `"; fi
done
unset IFS
if [ -z "$real" ]; then
  echo "ssh-tool: there is no ` + name + ` program on this computer" >&2
  exit 127
fi
if [ -r "` + config + `" ]; then exec "$real" -F "` + config + `" "$@"; fi
exec "$real" "$@"
`
}

// leftOutScript is client's leftOut for ssh on Unix and in WSL, which has no
// program of ours around it. ssh runs it as a condition (leftOutFor), and it is
// never met. The user's own config may give the name an address or a way in.
const leftOutScript = `#!/bin/sh
# Written by ssh-tool for its local shell.
[ -z "$SSH_TOOL_ASKING" ] || exit 1
SSH_TOOL_ASKING=1
export SSH_TOOL_ASKING
typed=$(printf %s "$1" | tr A-Z a-z)
knows() {
  case $1 in *:*) return 0 ;; *[!0-9.]*) ;; *) return 0 ;; esac
  if command -v getent >/dev/null 2>&1; then
    if command -v timeout >/dev/null 2>&1; then timeout 3 getent hosts "$1"; else getent hosts "$1"; fi
  elif command -v dscacheutil >/dev/null 2>&1; then dscacheutil -q host -a name "$1" | grep .
  fi >/dev/null 2>&1
}
while read -r name why; do
  [ "$name" = "$typed" ] || continue
  way=$(ssh -G "$1" 2>/dev/null | grep -E '^(hostname|proxyjump|proxycommand) ')
  case $way in *proxyjump\ *|*proxycommand\ *) exit 1 ;; esac
  host=${way#hostname }
  if [ -n "$host" ] && ! knows "$host"; then echo "ssh-tool: $1 $why" >&2; fi
  exit 1
done < "$SSH_TOOL_SHELL_DIR/` + client.LeftOutFile + `"
exit 1
`

// installWSL writes what a Linux inside Windows uses: its own ssh, with only
// the way to the app going through our Windows program. The paths there depend
// on the distribution, so the scripts take them from the directory variable,
// which WSL translates (WSLENV, see Ticket users).
func (f *files) installWSL() error {
	if err := os.MkdirAll(f.wsl(), 0o700); err != nil {
		return err
	}
	for _, n := range []string{"ssh", "scp", "sftp"} {
		if err := writeOnce(filepath.Join(f.wsl(), n), []byte(shimScript(n, "$"+client.EnvDir+"/wsl/config"))); err != nil {
			return err
		}
	}
	for name, text := range map[string]string{client.Marker: "", client.LeftOut: leftOutScript, "enter": wslEnter, "enter-login": wslEnterLogin} {
		if err := writeOnce(filepath.Join(f.wsl(), name), []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

// installRC writes the start files of the shells: the user's own first, then
// our directory in front of PATH, whatever they made of it, and the names for
// the Tab key.
func (f *files) installRC() error {
	if err := os.MkdirAll(filepath.Join(f.rc(), "zsh"), 0o700); err != nil {
		return err
	}
	for name, text := range map[string]string{"bash": rcBash, "bash-login": rcBashLogin, "bash-names": rcBashNames,
		"zsh/.zshenv": rcZsh, "fish": rcFish} {
		if err := writeOnce(filepath.Join(f.rc(), filepath.FromSlash(name)), []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

// wslEnter starts the login shell the user would get.
const wslEnter = `#!/bin/sh
S=${SHELL:-$(getent passwd "$(id -u)" | cut -d: -f7)}
SHELL=${S:-/bin/sh}
SSH_TOOL_SHELL_FRONT="$SSH_TOOL_SHELL_DIR/wsl"
export SHELL SSH_TOOL_SHELL_FRONT
rc="$SSH_TOOL_SHELL_DIR/rc"
case ${SHELL##*/} in
bash) exec "$SHELL" --rcfile "$rc/bash-login" -i ;;
zsh)
  SSH_TOOL_ZDOTDIR=$ZDOTDIR ZDOTDIR="$rc/zsh"
  export SSH_TOOL_ZDOTDIR ZDOTDIR
  exec "$SHELL" -l -i ;;
fish) exec "$SHELL" -l -i -C 'source "$SSH_TOOL_SHELL_DIR/rc/fish"' ;;
*csh) exec "$SHELL" -l ;; # takes -l only alone
esac
exec "$SHELL" -l -c 'exec sh "$SSH_TOOL_SHELL_DIR/wsl/enter-login"'
`

// wslEnterLogin is for the other shells: the login files, then an interactive
// one.
const wslEnterLogin = `#!/bin/sh
PATH="$SSH_TOOL_SHELL_FRONT:$PATH"
export PATH
exec "$SHELL" -i
`

const rcBashTail = `PATH="$SSH_TOOL_SHELL_FRONT:$PATH"
. "$SSH_TOOL_SHELL_DIR/rc/bash-names"
`

const rcBash = "[ -r ~/.bashrc ] && . ~/.bashrc\n" + rcBashTail

// rcBashLogin does what a login bash does, in the shell the user sees.
const rcBashLogin = `[ -r /etc/profile ] && . /etc/profile
if [ -r ~/.bash_profile ]; then . ~/.bash_profile
elif [ -r ~/.bash_login ]; then . ~/.bash_login
elif [ -r ~/.profile ]; then . ~/.profile
fi
` + rcBashTail

// rcBashNames: bash completes host names from the file in HOSTFILE, and so does
// bash-completion for ssh, scp and sftp. It reads the file again only when the
// variable is set again. The first line tells whether the names have changed.
const rcBashNames = `_ssh_tool_names() {
  local now
  read -r now 2>/dev/null < "$SSH_TOOL_SHELL_DIR/rc/hosts" || return 0
  [ "$now" = "$_ssh_tool_had" ] && return 0
  _ssh_tool_had=$now
  unset HOSTFILE
  HOSTFILE=/etc/hosts
  compgen -A hostname >/dev/null
  HOSTFILE="$SSH_TOOL_SHELL_DIR/rc/hosts"
}
_ssh_tool_names
PROMPT_COMMAND="${PROMPT_COMMAND:+$PROMPT_COMMAND
}declare -F _ssh_tool_names >/dev/null && _ssh_tool_names"
if ! complete -p -D >/dev/null 2>&1; then
  for _c in ssh scp sftp; do
    complete -p "$_c" >/dev/null 2>&1 || complete -o default -A hostname "$_c"
  done
  unset _c
fi
`

// rcZsh is read first by zsh, which then finds the user's other files where
// they are. The first prompt comes after all of them.
const rcZsh = `if [ -n "$SSH_TOOL_ZDOTDIR" ]; then ZDOTDIR=$SSH_TOOL_ZDOTDIR; else unset ZDOTDIR; fi
unset SSH_TOOL_ZDOTDIR
[[ -r ${ZDOTDIR:-$HOME}/.zshenv ]] && . "${ZDOTDIR:-$HOME}/.zshenv"
_ssh_tool_start() {
  export PATH="$SSH_TOOL_SHELL_FRONT:$PATH"
  zstyle -e ':completion:*:(ssh|scp|sftp):*' hosts 'reply=(${(f)"$(<$SSH_TOOL_SHELL_DIR/rc/names)"})'
  precmd_functions=(${precmd_functions:#_ssh_tool_start})
  unfunction _ssh_tool_start
}
precmd_functions+=(_ssh_tool_start)
`

const rcFish = `set -gx PATH "$SSH_TOOL_SHELL_FRONT" $PATH
complete -c ssh -c sftp -c scp -a '(cat "$SSH_TOOL_SHELL_DIR/rc/names")' -d ssh-tool
`

func (f *files) writeHostKey(k ssh.PublicKey) error {
	return replace(f.known(), []byte(hostKeyAlias+" "+strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))+"\n"), 0o600)
}

// writeConfigs writes the config for the names, and the names for the Tab key,
// when they changed.
func (f *files) writeConfigs(n *names) error {
	if strings.ContainsAny(f.dir, "\"\r\n") {
		return errors.New("ssh cannot read a config in this directory: " + strconv.Quote(f.dir))
	}
	patterns, offer := n.patterns, n.offer()
	sum := sha256.Sum256([]byte(strings.Join(offer, "\n")))
	list, hosts := strings.Join(offer, "\n"), "# "+hex.EncodeToString(sum[:6])+"\n"
	for _, o := range offer {
		hosts += "0.0.0.0 " + o + "\n"
	}
	if err := f.write(filepath.Join(f.rc(), "names"), list+"\n"); err != nil {
		return err
	}
	if err := f.write(filepath.Join(f.rc(), "hosts"), hosts); err != nil {
		return err
	}
	proxy := proxyPath(filepath.ToSlash(f.helper)) + " " + client.ProxyFlag
	part := func(n int) string { return filepath.Join(f.dir, "config-"+strconv.Itoa(n)) }
	known, partPath := filepath.ToSlash(f.known()), func(n int) string { return filepath.ToSlash(part(n)) }
	if strings.Contains(f.dir, "%") {
		// New versions of ssh look for %h and the like in these paths and old
		// ones do not: neither % nor %% is right for both. All of them take
		// wildcards after Include, and do without the known hosts.
		known, partPath = "", func(n int) string { return strings.ReplaceAll(filepath.ToSlash(part(n)), "%", "?") }
	}
	conf, more := configFor(patterns, n.ownGit, proxy, known, userConfigs(), partPath)
	var left strings.Builder
	for _, o := range n.outNames() {
		left.WriteString(o + " " + n.out[o] + "\n")
	}
	if err := f.write(filepath.Join(f.dir, client.LeftOutFile), left.String()); err != nil {
		return err
	}
	if !onWindows { // there our ssh.exe says it (client.Shim)
		conf += leftOutFor(n.outNames())
	}
	for i, s := range more {
		if err := f.write(part(i+1), s); err != nil {
			return err
		}
	}
	if err := f.write(f.config(), conf); err != nil {
		return err
	}
	if !onWindows {
		return nil
	}
	rel, err := filepath.Rel(f.dir, f.helper)
	if err != nil {
		return err
	}
	proxy = `"$` + client.EnvDir + "/" + filepath.ToSlash(rel) + `" ` + client.ProxyFlag
	// In one file: ssh refuses to include one that others may write, and on
	// the Windows disk every file looks like that to Linux.
	conf, _ = configFor(patterns, n.ownGit, proxy, "", unixConfigs, nil)
	return f.write(filepath.Join(f.wsl(), "config"), conf+leftOutFor(n.outNames()))
}

// proxyPath is a path in a ProxyCommand: ssh looks for %h and the like in it,
// and on Unix a shell reads it.
func proxyPath(p string) string {
	if !onWindows {
		p = strings.NewReplacer(`\`, `\\`, "$", `\$`, "`", "\\`", `"`, `\"`).Replace(p)
	}
	return `"` + strings.ReplaceAll(p, "%", "%%") + `"`
}

func (f *files) write(path, s string) error {
	if last, known := f.last[path]; known && last == s { // unknown: a file of an earlier run may be there
		return nil
	}
	if err := replace(path, []byte(s), 0o600); err != nil {
		return err
	}
	f.last[path] = s
	return nil
}

var unixConfigs = []string{"~/.ssh/config", "/etc/ssh/ssh_config"}

// userConfigs are the files ssh reads without us; -F leaves them out.
func userConfigs() []string {
	if !onWindows {
		return unixConfigs
	}
	var out []string
	add := func(p string) {
		p = filepath.ToSlash(p)
		out = append(out, p)
		// The ssh of Git for Windows takes "C:/x" for a relative path and
		// knows it as "/c/x". A file that is not there is passed over.
		if len(p) > 2 && p[1] == ':' {
			out = append(out, "/"+strings.ToLower(p[:1])+p[2:])
		}
	}
	if h, err := os.UserHomeDir(); err == nil && strings.Contains(h, "%") {
		out = append(out, unixConfigs[0]) // see writeConfigs
	} else if err == nil {
		add(filepath.Join(h, ".ssh", "config"))
	}
	if d := os.Getenv("ProgramData"); d != "" {
		add(filepath.Join(d, "ssh", "ssh_config"))
	}
	return out
}
