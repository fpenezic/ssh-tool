package ssh

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Read-only command classification for the MCP bridge. When an external LLM
// asks to run a command on a shared session, commands that clearly only READ
// state auto-run; anything else raises an approval modal. This is deliberately
// conservative: when in doubt, NOT read-only (-> prompt). It is a convenience
// gate to cut approval fatigue on obvious reads, never a security boundary on
// its own - the approval modal is the real control.

// readOnlyCommands is the built-in allowlist of leading command tokens that
// only inspect state. A command auto-runs only if EVERY segment of a pipeline
// (split on |, &&, ||, ; and newlines) starts with one of these, passes its
// argument check (argsReadOnly) AND the whole line carries
// no mutation markers (see mutationMarkers / redirection checks).
//
// Not here on purpose: awk and sed (system(), sed's e / w commands and -i
// make an edit or a shell out look like a filter), less / more (an
// interactive pager can run commands). A user who wants them auto-run adds
// them to mcp_readonly_extra, which is their call.
var readOnlyCommands = map[string]bool{
	"cat": true, "ls": true, "head": true, "tail": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"find": true, "locate": true, "file": true, "stat": true, "readlink": true,
	"realpath": true, "wc": true, "sort": true, "uniq": true, "cut": true,
	"tr": true, "column": true, "nl": true,
	"journalctl": true, "dmesg": true, "uptime": true, "who": true, "w": true,
	"whoami": true, "id": true, "groups": true, "hostname": true, "uname": true,
	"date": true, "env": true, "printenv": true, "echo": true, "which": true,
	"type": true, "ps": true, "pstree": true, "top": true, "htop": true,
	"free": true, "df": true, "du": true, "lsblk": true, "lsof": true,
	"mount": true, "ss": true, "netstat": true, "ip": true, "ifconfig": true,
	"ping": true, "traceroute": true, "dig": true, "nslookup": true, "host": true,
	"getent": true, "lscpu": true, "lsmod": true, "lspci": true, "lsusb": true,
	"vmstat": true, "iostat": true, "sar": true, "cksum": true, "md5sum": true,
	"sha256sum": true, "tree": true, "basename": true, "dirname": true,
	"true": true, "false": true, "test": true, "sleep": true, "seq": true,
	"tac": true, "rev": true, "cmp": true, "diff": true, "comm": true,
	"strings": true, "hexdump": true, "od": true, "xxd": true, "tty": true,
	"pwd": true, "arch": true, "nproc": true, "cal": true,
}

// subcommandReadOnly gates tools whose read-only-ness depends on the first
// argument (verb). For these, the leading token alone is not enough - the
// second token must be an inspect verb.
var subcommandReadOnly = map[string]map[string]bool{
	"systemctl": {
		"status": true, "show": true, "is-active": true, "is-enabled": true,
		"is-failed": true, "list-units": true, "list-unit-files": true,
		"list-timers": true, "cat": true, "get-default": true,
	},
	"docker": {
		"ps": true, "logs": true, "inspect": true, "images": true, "top": true,
		"stats": true, "port": true, "version": true, "info": true, "events": true,
	},
	"kubectl": {
		"get": true, "describe": true, "logs": true, "top": true,
		"explain": true, "version": true, "api-resources": true,
	},
	"git": {
		"status": true, "log": true, "diff": true, "show": true, "branch": true,
		"remote": true, "config": true, "rev-parse": true, "describe": true,
		"ls-files": true, "blame": true, "tag": true, "reflog": true, "shortlog": true,
	},
	"apt":       {"list": true, "show": true, "policy": true, "search": true},
	"apt-cache": {"policy": true, "show": true, "search": true, "showpkg": true, "stats": true},
	"dpkg":      {"-l": true, "-L": true, "-s": true, "-S": true, "--list": true, "--status": true},
	"rpm":       {"-q": true, "-qa": true, "-qi": true, "-ql": true},
	"snap":      {"list": true, "info": true, "version": true},
	"pip":       {"list": true, "show": true, "freeze": true},
	"pip3":      {"list": true, "show": true, "freeze": true},
	"npm":       {"ls": true, "list": true, "view": true, "outdated": true},
}

// argsReadOnly vets the arguments of allowlisted commands that have a write,
// exec or set mode behind a flag or an extra operand (find -delete, sort -o,
// date -s, ip link set, git branch <new>). A command missing here is
// read-only whatever its arguments.
var argsReadOnly = map[string]func(args []string) bool{
	"find": func(a []string) bool {
		return !anyArg(a, "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls")
	},
	"sort": func(a []string) bool {
		return !hasShortFlag(a, 'o') && !longOpt(a, "--output", "--compress-program")
	},
	"date": dateArgsReadOnly,
	"hostname": func(a []string) bool {
		return len(operands(a)) == 0 && !hasShortFlag(a, 'F', 'b') && !longOpt(a, "--file", "--boot")
	},
	"dmesg": func(a []string) bool {
		return !hasShortFlag(a, 'c', 'C', 'D', 'E', 'n') &&
			!longOpt(a, "--clear", "--read-clear", "--console-on", "--console-off", "--console-level")
	},
	"journalctl": func(a []string) bool {
		return !longOpt(a, "--vacuum-size", "--vacuum-time", "--vacuum-files", "--rotate", "--flush", "--sync", "--relinquish-var",
			"--smart-relinquish-var", "--setup-keys", "--update-catalog", "--cursor-file")
	},
	"ss":   func(a []string) bool { return !hasShortFlag(a, 'K', 'D') && !longOpt(a, "--kill", "--diag") },
	"file": func(a []string) bool { return !hasShortFlag(a, 'C') && !longOpt(a, "--compile") },
	"tree": func(a []string) bool { return !hasShortFlag(a, 'o', 'R') },
	"sar":  func(a []string) bool { return !hasShortFlag(a, 'o') },
	"test": func(a []string) bool { return !anyArg(a, "-v", "-R") }, // both evaluate the name they are given
	"lsof": func(a []string) bool { return !hasShortFlag(a, 'D') },  // may write its device cache
	"rg":   func(a []string) bool { return !anyArgPrefix(a, "--pre", "--hostname-bin") },
	"uniq": func(a []string) bool { return len(operands(a)) <= 1 }, // a 2nd operand is the output file
	"xxd": func(a []string) bool {
		return len(operands(a)) <= 1 && !hasShortFlag(a, 'r') && !anyArgPrefix(a, "-revert")
	},
	"mount": func(a []string) bool { return onlyFlags(a, "-l", "-v", "-V") },
	"ifconfig": func(a []string) bool { // "-promisc" and the like are settings
		return len(operands(a)) <= 1 && onlyFlags(nonOperands(a), "-a", "-s", "-v")
	},
	"env": func(a []string) bool { return len(a) == 0 }, // env CMD runs CMD
	"ip":  ipArgsReadOnly,
}

// dateArgsReadOnly: an operand is a format (+...) or else the time to set.
func dateArgsReadOnly(a []string) bool {
	if hasShortFlag(a, 's') || longOpt(a, "--set") {
		return false
	}
	for i := 0; i < len(a); i++ {
		switch arg := a[i]; {
		case arg == "-d", arg == "-r", arg == "-f", arg == "-ud", arg == "--date", arg == "--reference", arg == "--file":
			i++ // its value
		case arg == "--" || !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+"):
			return false
		}
	}
	return true
}

// ipArgsReadOnly is an allowlist, not a denylist: iproute2 accepts any
// unique prefix of a verb or option ("ip r d default" is route delete,
// "ip -ba FILE" is batch), so matching write verbs exactly let abbreviated
// writes through. Here the command after the object must be absent (the
// object's default listing) or one of the full read verbs; anything else,
// abbreviations of show included, goes to approval.
func ipArgsReadOnly(a []string) bool {
	i := 0
	for i < len(a) && strings.HasPrefix(a[i], "-") {
		opt := a[i]
		if strings.HasPrefix(opt, "--") {
			opt = opt[1:] // ip treats --opt like -opt
		}
		if v, _, ok := strings.Cut(opt, "="); ok {
			opt = v
		}
		// -b / -batch reads commands from a file; -force only matters with
		// it. "-br" is -brief, which is not a prefix of -batch.
		if ipOptPrefix(opt, "-batch", 2) || ipOptPrefix(opt, "-force", 3) {
			return false
		}
		i++
		// Options that take a separate value.
		if ipOptPrefix(opt, "-family", 2) || ipOptPrefix(opt, "-netns", 2) ||
			ipOptPrefix(opt, "-loops", 2) || ipOptPrefix(opt, "-rcvbuf", 3) {
			i++
		}
	}
	rest := a[min(i, len(a)):]
	if len(rest) == 0 {
		return true // bare "ip": usage text
	}
	rest = rest[1:] // the object (link, addr, route, ...; abbreviations allowed)
	// Objects with a sub-object before the command: ip xfrm state list,
	// ip mptcp endpoint show, ip sr tunsrc show, ip ioam namespace show.
	switch obj := a[i]; {
	case ipOptPrefix(obj, "xfrm", 1), obj == "mptcp", obj == "sr", obj == "ioam":
		if len(rest) > 0 {
			rest = rest[1:]
		}
	}
	if len(rest) == 0 {
		return true
	}
	switch rest[0] {
	case "show", "list", "lst", "get", "help":
		return true
	}
	return false
}

// ipOptPrefix reports whether opt is an iproute2 abbreviation of the full
// option name: at least min characters long and a prefix of it.
func ipOptPrefix(opt, full string, min int) bool {
	return len(opt) >= min && strings.HasPrefix(full, opt)
}

// subcommandArgs vets all arguments of a subcommand tool, whatever the verb:
// options that write, or name a program or a config that names one. For the
// package tools only display options are known to be harmless.
var subcommandArgs = map[string]func(args []string) bool{
	"systemctl": func(a []string) bool { return !hasShortFlag(a, 'H') && !longOpt(a, "--host") }, // runs ssh
	"kubectl":   func(a []string) bool { return !anyArgPrefix(a, "--kubeconfig", "--cache-dir", "--profile") },
	"apt":       aptArgsReadOnly,
	"apt-cache": aptArgsReadOnly,
	"dpkg":      func(a []string) bool { return len(nonOperands(a[1:])) == 0 },
	"rpm": func(a []string) bool {
		return onlyFlags(nonOperands(a[1:]), "-a", "-i", "-l", "-c", "-d", "-R", "-s", "--all", "--info", "--list", "--changelog",
			"--requires", "--provides", "--scripts", "--last")
	},
	"pip":  pipArgsReadOnly,
	"pip3": pipArgsReadOnly,
	"npm": func(a []string) bool {
		return knownOptions(a, "-g", "--global", "-a", "--all", "--depth", "--json", "--long", "-l", "--parseable", "-p", "--omit", "--prod")
	},
}

func aptArgsReadOnly(a []string) bool {
	return !hasShortFlag(a, 'o', 'c') && !longOpt(a, "--option", "--config-file")
}

func pipArgsReadOnly(a []string) bool {
	return knownOptions(a, "-o", "--outdated", "-u", "--uptodate", "-f", "--files", "-v", "--verbose", "--user", "--local", "-l",
		"--not-required", "--format", "--pre", "--all")
}

// knownOptions: every option, up to its "=", is one of allowed.
func knownOptions(args []string, allowed ...string) bool {
	for _, o := range nonOperands(args) {
		name, _, _ := strings.Cut(o, "=")
		if !slices.Contains(allowed, name) {
			return false
		}
	}
	return true
}

// subArgsReadOnly vets the arguments after an allowed subcommand verb where
// the verb has a writing form (git branch NAME creates a branch).
var subArgsReadOnly = map[string]map[string]func(args []string) bool{
	"git": {
		"config": func(a []string) bool {
			if len(a) > 0 && anyArg(a[:1], "--global", "--system", "--local") {
				a = a[1:]
			}
			// The read option in front: "config KEY VALUE --get" and
			// "config -- KEY -l" set KEY.
			return len(a) > 0 && anyArg(a[:1], "--get", "--get-all", "--get-regexp", "--list", "-l") &&
				!anyArg(a, "--unset", "--unset-all", "--add", "--replace-all", "--rename-section", "--remove-section", "--edit", "-e")
		},
		"branch": func(a []string) bool {
			return onlyFlags(a, "-a", "-r", "-l", "-v", "-vv", "--all", "--remotes", "--list", "--show-current")
		},
		"tag": func(a []string) bool { return onlyFlags(a, "-l", "--list", "-n") },
		// The diff-producing verbs take --output (writes a file) and
		// --ext-diff (runs the configured external diff program).
		"diff":     gitDiffArgsReadOnly,
		"log":      gitDiffArgsReadOnly,
		"show":     gitDiffArgsReadOnly,
		"shortlog": gitDiffArgsReadOnly,
		// git reflog is "show" by default; expire and delete rewrite it.
		"reflog": func(a []string) bool {
			return gitDiffArgsReadOnly(a) && (len(a) == 0 || strings.HasPrefix(a[0], "-") || a[0] == "show" || a[0] == "exists")
		},
		"remote": func(a []string) bool {
			return len(a) == 0 || onlyFlags(a, "-v", "--verbose") || (len(a) >= 1 && (a[0] == "show" || a[0] == "get-url"))
		},
	},
}

func gitDiffArgsReadOnly(a []string) bool {
	return !longOpt(a, "--output", "--ext-diff")
}

// longOpt reports whether an argument is one of the long options, or a GNU
// abbreviation of one (--out=x for --output).
func longOpt(args []string, full ...string) bool {
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if len(name) < 3 || !strings.HasPrefix(name, "--") {
			continue
		}
		for _, f := range full {
			if strings.HasPrefix(f, name) {
				return true
			}
		}
	}
	return false
}

// operands are the arguments that are no options: a lone "-" (standard
// input) and all after "--" count.
func operands(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "--" {
			return append(out, args[i+1:]...)
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// nonOperands are the options.
func nonOperands(args []string) []string {
	var out []string
	for _, a := range args {
		if a == "--" {
			break
		}
		if a != "-" && strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

func anyArg(args []string, want ...string) bool {
	for _, a := range args {
		for _, w := range want {
			if a == w {
				return true
			}
		}
	}
	return false
}

func anyArgPrefix(args []string, want ...string) bool {
	for _, a := range args {
		for _, w := range want {
			if strings.HasPrefix(a, w) {
				return true
			}
		}
	}
	return false
}

// hasShortFlag reports whether a short-option cluster (-x, -abx) contains
// any of letters. Long options (--x) are not short flags.
func hasShortFlag(args []string, letters ...byte) bool {
	for _, a := range args {
		if len(a) < 2 || a[0] != '-' || a[1] == '-' {
			continue
		}
		for _, l := range letters {
			if strings.IndexByte(a[1:], l) >= 0 {
				return true
			}
		}
	}
	return false
}

// onlyFlags: every arg is one of allowed (no operand that would name a new
// branch or tag).
func onlyFlags(args []string, allowed ...string) bool {
	for _, a := range args {
		if !anyArg([]string{a}, allowed...) {
			return false
		}
	}
	return true
}

// safeEnvPrefix lists VAR=val prefixes that only change formatting. Any
// other assignment can change what a read-only command runs (PAGER,
// LESSOPEN, GIT_PAGER, LD_PRELOAD, GIT_EXTERNAL_DIFF), so it prompts.
func safeEnvPrefix(name string) bool {
	switch name {
	case "LANG", "LANGUAGE", "TZ", "TERM", "COLUMNS", "LINES", "NO_COLOR":
		return true
	}
	return strings.HasPrefix(name, "LC_")
}

// mutationTokens are command names that ALWAYS force approval regardless of
// context - even if they somehow slipped through as a "read" they mutate or
// escalate. A pipeline containing any of these is never auto-run.
var mutationTokens = map[string]bool{
	"sudo": true, "su": true, "doas": true, "rm": true, "rmdir": true,
	"mv": true, "cp": true, "dd": true, "tee": true, "install": true,
	"mkdir": true, "touch": true, "ln": true, "chmod": true, "chown": true,
	"chgrp": true, "truncate": true, "shred": true, "kill": true, "killall": true,
	"pkill": true, "reboot": true, "shutdown": true, "halt": true, "poweroff": true,
	"mkfs": true, "fdisk": true, "parted": true, "wipefs": true, "swapon": true,
	"swapoff": true, "modprobe": true, "insmod": true, "rmmod": true,
	"iptables": true, "nft": true, "route": true, "sysctl": true,
	"useradd": true, "userdel": true, "usermod": true, "passwd": true,
	"crontab": true, "at": true, "systemd-run": true,
	"curl": true, "wget": true, // fetch+execute risk; make the user look
	"nc": true, "ncat": true, "socat": true,
	"eval": true, "exec": true, "source": true,
	"bash": true, "sh": true, "zsh": true, "fish": true, "python": true,
	"python3": true, "perl": true, "ruby": true, "node": true, "php": true,
	"vi": true, "vim": true, "nano": true, "emacs": true, "ed": true,
}

// IsReadOnly reports whether command is safe to auto-run without an approval
// modal. extra is the user-configured additional allowlist of leading tokens
// (from the mcp_readonly_extra setting); it can widen the allowlist but never
// overrides the mutation blocklist or the structural rejections below.
func IsReadOnly(command string, extra []string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}

	// Redirection, substitution, backgrounding and whatever else the word
	// parser does not know (shellSegments) make intent opaque -> prompt.
	extraSet := map[string]bool{}
	for _, e := range extra {
		if e = strings.TrimSpace(e); e != "" {
			extraSet[e] = true
		}
	}

	// Split into pipeline/sequence segments; EVERY segment must be read-only.
	segments, parsed := shellSegments(command)
	if !parsed || len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		fields := make([]string, len(seg))
		for i, w := range seg {
			fields[i] = w.text
		}
		cmd := stripEnvAssignments(fields)
		if len(cmd) == 0 {
			// Segment was only VAR=val assignments with no command - that sets
			// state for later; treat as not auto-runnable.
			return false
		}
		for _, tok := range fields[:len(fields)-len(cmd)] {
			if !safeEnvPrefix(tok[:strings.IndexByte(tok, '=')]) {
				return false
			}
		}
		lead, args := cmd[0], cmd[1:]
		words := seg[len(fields)-len(cmd):]
		if words[0].dynamic {
			return false
		}
		// An argument the shell may still turn into another one is fine only
		// where no argument matters.
		dynamic := slices.ContainsFunc(words[1:], func(w shellWord) bool { return w.dynamic })

		// A second operand is a file they write to, or an address to set: one
		// word that may become two.
		if (lead == "uniq" || lead == "xxd" || lead == "ifconfig") && slices.ContainsFunc(words[1:], func(w shellWord) bool { return w.glob }) {
			dynamic = true
		}

		if mutationTokens[lead] {
			return false
		}
		if extraSet[lead] {
			continue
		}
		if readOnlyCommands[lead] {
			if check, ok := argsReadOnly[lead]; ok && (dynamic || !check(args)) {
				return false
			}
			continue
		}
		if verbs, ok := subcommandReadOnly[lead]; ok {
			// Need a subcommand and it must be an inspect verb. Find the first
			// non-flag-ish token after the command for tools like git/systemctl;
			// for dpkg/rpm the verb IS a flag, so just check any token matches.
			if dynamic || !segmentSubcommandOK(args, verbs) {
				return false
			}
			if check, ok := subcommandArgs[lead]; ok && !check(args) {
				return false
			}
			if check, ok := subArgsReadOnly[lead][args[0]]; ok && !check(args[1:]) {
				return false
			}
			continue
		}
		return false
	}
	return true
}

// splitSegments breaks a command line on the shell operators that chain
// separate commands: |, ||, &&, ; and a newline (the remote shell runs each
// line as its own command; missing it let "ls\nrm -rf x" classify as ls).
// It knows no quotes: IsDangerous drops them before (dangerText), IsReadOnly
// has a parser of its own (shellSegments).
func splitSegments(command string) []string {
	// Normalise the two-char operators to a single sentinel first, then split
	// on the sentinel and the single-char separators.
	repl := strings.NewReplacer("&&", "\x00", "||", "\x00", "|", "\x00", ";", "\x00", "\r\n", "\x00", "\n", "\x00", "\r", "\x00")
	parts := strings.Split(repl.Replace(command), "\x00")
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// stripEnvAssignments drops leading VAR=value tokens (env prefixes) so
// `FOO=bar ls` classifies on `ls`.
func stripEnvAssignments(fields []string) []string {
	i := 0
	for i < len(fields) && isEnvAssignment(fields[i]) {
		i++
	}
	return fields[i:]
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for _, r := range name {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// segmentSubcommandOK checks whether the first meaningful token in args is an
// approved inspect verb. For flag-style verbs (dpkg -l) the verb is the first
// token; for word verbs (git status) skip leading global flags is unnecessary
// here because git's read verbs come first in practice - if a global flag
// precedes the verb we conservatively return false (prompt).
func segmentSubcommandOK(args []string, verbs map[string]bool) bool {
	if len(args) == 0 {
		return false
	}
	return verbs[args[0]]
}

// ---- Catastrophic-command classifier for the MCP "YOLO" grant ----
//
// IsDangerous is a HARD safety net: under the read-run-yolo grant the LLM's
// writes auto-run WITHOUT a per-command prompt, but a command IsDangerous flags
// still raises the approval modal. It is deliberately CATASTROPHIC-ONLY - it is
// not the broad mutationTokens set (which includes mkdir/touch/git and would
// make YOLO prompt on nearly everything). It targets the handful of commands
// that can destroy a host or take it offline in one shot: recursive delete of a
// root-ish path, disk/filesystem wipe, block-device overwrite, mass permission
// change on root, a fork bomb, and power-off. When in doubt it errs toward
// DANGEROUS (prompt), the safe direction. It is a safety net, NOT a complete
// audit - the user is still in control via the grant and the activity log.

// dangerBlockDeviceRedirect catches `> /dev/sda`, `>> /dev/nvme0n1`, etc. -
// overwriting a raw block device. Loop / null / zero / tty are not disks.
var dangerBlockDeviceRedirect = regexp.MustCompile(`>>?\s*/dev/(sd[a-z]|nvme\d|vd[a-z]|hd[a-z]|mmcblk\d|xvd[a-z])`)

// dangerForkBomb catches the classic `:(){ :|:& };:` and minor spacing variants.
var dangerForkBomb = regexp.MustCompile(`:\s*\(\s*\)\s*\{.*:\s*\|\s*:\s*&`)

// dangerDDToDevice catches `dd ... of=/dev/sdX` (writing an image straight onto
// a disk). `of=./file` or `of=/tmp/x` is fine.
var dangerDDToDevice = regexp.MustCompile(`\bof=/dev/(sd[a-z]|nvme\d|vd[a-z]|hd[a-z]|mmcblk\d|xvd[a-z])`)

// rootishTarget reports whether a token is a path so broad that a recursive
// operation on it is catastrophic: /, /*, ~, $HOME, ., .., a bare *, or a
// top-level system dir. Trailing slashes are ignored.
func rootishTarget(tok string) bool {
	t := strings.TrimRight(strings.TrimSpace(tok), "/")
	switch t {
	case "", "/", "/*", "*", "~", "~/*", "$HOME", "${HOME}", ".", "..", "/.":
		return true
	}
	// Top-level system directories: /etc, /usr, /var, /bin, /boot, /lib, /root,
	// /home, /opt, /sys, /proc, /dev - and their bare wildcard forms.
	sys := map[string]bool{
		"/etc": true, "/usr": true, "/var": true, "/bin": true, "/sbin": true,
		"/boot": true, "/lib": true, "/lib64": true, "/root": true, "/home": true,
		"/opt": true, "/sys": true, "/proc": true, "/dev": true, "/srv": true,
	}
	if sys[t] {
		return true
	}
	if strings.HasSuffix(t, "/*") && sys[strings.TrimSuffix(t, "/*")] {
		return true
	}
	return false
}

// hasRecursiveFlag reports whether any token is a recursive flag (-r, -R,
// --recursive, or a combined short flag containing r like -rf / -fr).
func hasRecursiveFlag(fields []string) bool {
	for _, f := range fields {
		if f == "--recursive=true" || len(f) > 2 && strings.HasPrefix("--recursive", f) {
			return true
		}
		if len(f) >= 2 && f[0] == '-' && f[1] != '-' {
			if strings.ContainsAny(f[1:], "rR") {
				return true
			}
		}
	}
	return false
}

// stripPrivilegePrefix drops a leading sudo/doas (and their flags) so the real
// command underneath is classified: `sudo rm -rf /` classifies on `rm -rf /`.
// `sudo -u www bash` still leaves `bash`, which the caller's switch doesn't flag
// as catastrophic on its own - that is fine, IsDangerous is a catastrophic-only
// net, and sudo itself already forces a prompt under the read-run gate's
// IsReadOnly=false path anyway.
func stripPrivilegePrefix(cmd []string) []string {
	if len(cmd) == 0 {
		return cmd
	}
	if cmd[0] != "sudo" && cmd[0] != "doas" {
		return cmd
	}
	i := 1
	// Skip sudo flags and any VAR=val it sets, up to the wrapped command.
	for i < len(cmd) {
		tok := cmd[i]
		if strings.HasPrefix(tok, "-") {
			// -u / -g / -p take an argument; skip it too.
			if tok == "-u" || tok == "-g" || tok == "-p" || tok == "-C" || tok == "-h" {
				i += 2
				continue
			}
			i++
			continue
		}
		if isEnvAssignment(tok) {
			i++
			continue
		}
		break
	}
	return cmd[i:]
}

// nonFlagArgs returns the args that are not flags (don't start with '-').
func nonFlagArgs(fields []string) []string {
	var out []string
	for _, f := range fields {
		if !strings.HasPrefix(f, "-") {
			out = append(out, f)
		}
	}
	return out
}

// IsDangerous reports whether command contains a catastrophic operation that
// must prompt even under the YOLO grant. It splits the line the same way
// IsReadOnly does and flags the command if ANY segment is catastrophic.
func IsDangerous(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}

	// Whole-line patterns (redirects and fork bombs span the raw text).
	if dangerBlockDeviceRedirect.MatchString(command) ||
		dangerForkBomb.MatchString(command) ||
		dangerDDToDevice.MatchString(command) {
		return true
	}

	for _, text := range dangerText(command) {
		if dangerBlockDeviceRedirect.MatchString(text) || dangerDDToDevice.MatchString(text) || dangerousSegments(text) {
			return true
		}
	}
	return false
}

// dangerousSegments: one of the commands in text is catastrophic.
func dangerousSegments(text string) bool {
	for _, seg := range splitSegments(text) {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		cmd := stripEnvAssignments(fields)
		cmd = stripPrivilegePrefix(cmd)
		for i, tok := range cmd {
			cmd[i] = dangerToken(tok)
		}
		// Every position may start the command: wrappers (command, env,
		// nice, timeout, xargs, nohup...) put it later in the line, and a
		// false positive only costs a prompt.
		for i := range cmd {
			if dangerousCommand(path.Base(cmd[i]), cmd[i+1:]) {
				return true
			}
		}
	}
	return false
}

// dangerText is a command line for the word checks: quotes and backslashes
// dropped, and what starts another command (&, a subshell, a substitution)
// turned into a segment break. In quotes such a sign can be part of a name
// ('/tmp/a&b') or of a command given to sh -c, so the callers look at both
// readings. Braces stay, for ${HOME}. A false hit costs a question.
func dangerText(command string) []string {
	command = shellSigns.Replace(command)
	return []string{dangerTextReplacer.Replace(command), dangerNamesReplacer.Replace(command)}
}

var (
	dangerTextReplacer = strings.NewReplacer("\\\n", "", `\`, "", `"`, "", "'", "",
		"$(", ";", "(", ";", ")", ";", "`", ";", "&", ";")
	dangerNamesReplacer = strings.NewReplacer("\\\n", "", `\`, "", `"`, "", "'", "")
)

// dangerToken undoes the quoting a shell would: "$HOME", '/' and \rm are
// $HOME, / and rm to the classifier.
func dangerToken(tok string) string {
	if len(tok) >= 2 && (tok[0] == '"' || tok[0] == '\'') && tok[len(tok)-1] == tok[0] {
		tok = tok[1 : len(tok)-1]
	}
	return strings.TrimPrefix(tok, `\`)
}

// dangerousCommand reports a catastrophic lead with its args.
func dangerousCommand(lead string, args []string) bool {
	switch {
	case lead == "rm":
		// Recursive/forced delete of a root-ish or wildcard target.
		if hasRecursiveFlag(args) {
			for _, t := range nonFlagArgs(args) {
				if rootishTarget(t) {
					return true
				}
			}
		}
	case lead == "chmod" || lead == "chown" || lead == "chgrp":
		// Mass recursive permission/ownership change on a root-ish path,
		// or the notorious `chmod -R 000`.
		if hasRecursiveFlag(args) {
			for _, t := range nonFlagArgs(args) {
				if rootishTarget(t) {
					return true
				}
			}
		}
		for _, a := range args {
			if a == "000" {
				if hasRecursiveFlag(args) {
					return true
				}
			}
		}
	case strings.HasPrefix(lead, "mkfs"):
		return true
	case lead == "wipefs" || lead == "blkdiscard" || lead == "fdisk" ||
		lead == "parted" || lead == "sgdisk" || lead == "shred" ||
		lead == "mkswap":
		return true
	case lead == "swapoff":
		for _, a := range args {
			if a == "-a" || a == "--all" {
				return true
			}
		}
	case lead == "shutdown" || lead == "reboot" || lead == "halt" ||
		lead == "poweroff":
		return true
	case lead == "init" || lead == "telinit":
		for _, a := range args {
			if a == "0" || a == "6" {
				return true
			}
		}
	}
	return false
}
