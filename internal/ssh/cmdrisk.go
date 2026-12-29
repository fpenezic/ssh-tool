package ssh

import (
	"path"
	"regexp"
	"strings"
)

// ShellRisks lists, in plain words, what a shell command line does that a
// reviewer should know before approving it: running as another user,
// deleting, overwriting, piping into a shell, stopping services, and so on.
// It is shown next to the LLM's own explanation in the approval prompt and
// is computed here, independently of the LLM, so a description that leaves
// something out is visible. A heuristic, not a parser: it may flag more than
// the command does, never meant to decide anything by itself.
func ShellRisks(command string) []string {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if IsDangerous(command) {
		add("can destroy data or stop the host (ssh-tool treats it as catastrophic)")
	}
	if overwritesFile(command) {
		add("overwrites a file (>)")
	}
	if riskPipeShell.MatchString(command) {
		add("pipes text into a shell, which runs it")
	}
	var segs []string
	for _, text := range dangerText(command) {
		segs = append(segs, splitSegments(text)...)
	}
	for _, seg := range segs {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		cmd := stripEnvAssignments(fields)
		for i, tok := range cmd {
			cmd[i] = dangerToken(tok)
		}
		for i := range cmd {
			lead := path.Base(cmd[i])
			args := cmd[i+1:]
			if r := shellRisk(lead, args); r != "" {
				add(r)
			}
		}
	}
	return out
}

var (
	riskPipeShell = regexp.MustCompile(`\|\s*(sudo\s+(-\S+\s+)*)?(env\s+)?(/usr)?(/bin/)?(ba|z|da|k|fi)?sh\b`)
)

// overwritesFile reports a > into a file: not >> (an append), not a
// descriptor (>&2), not the harmless device files. A scan rather than a
// regexp, so redirects written back to back (>/dev/null>out.txt) are each
// seen. A target ends at the next shell metacharacter.
func overwritesFile(command string) bool {
	for i := 0; i < len(command); i++ {
		if command[i] != '>' {
			continue
		}
		if i+1 < len(command) && command[i+1] == '>' {
			i++ // >> appends; skip both
			continue
		}
		j := i + 1
		if j < len(command) && command[j] == '|' {
			j++ // >| overwrites despite noclobber
		}
		dup := false
		if j < len(command) && command[j] == '&' {
			dup = true // >&target: a descriptor, or (bash) a file
			j++
		}
		for j < len(command) && (command[j] == ' ' || command[j] == '\t') {
			j++
		}
		k := j
		for k < len(command) && !strings.ContainsRune(" \t;|&<>()\n", rune(command[k])) {
			k++
		}
		target := command[j:k]
		if dup && (target == "-" || isDigits(target)) {
			continue // >&2, >& 2, >&-: descriptors
		}
		switch target {
		case "", "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty":
			continue
		}
		return true
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func shellRisk(lead string, args []string) string {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch lead {
	case "sudo", "su", "doas", "pkexec":
		return "runs as another user (" + lead + ")"
	case "rm", "rmdir", "shred", "unlink":
		if lead == "rm" && hasRecursiveFlag(args) {
			return "deletes files and directories recursively (rm -r)"
		}
		return "deletes files (" + lead + ")"
	case "mv":
		return "moves or renames files (mv)"
	case "truncate":
		return "empties or cuts files (truncate)"
	case "chmod", "chown", "chgrp", "setfacl":
		if hasRecursiveFlag(args) {
			return "changes permissions or owners recursively (" + lead + " -R)"
		}
		return "changes permissions or owners (" + lead + ")"
	case "kill", "killall", "pkill":
		return "stops processes (" + lead + ")"
	case "reboot", "shutdown", "poweroff", "halt":
		return "restarts or stops the host (" + lead + ")"
	case "systemctl", "service", "rc-service":
		for _, a := range args {
			switch a {
			case "stop", "restart", "reload", "disable", "mask", "kill", "isolate", "reboot", "poweroff":
				return "stops, restarts or disables a service (" + lead + " " + a + ")"
			}
		}
	case "dd", "mkfs", "fdisk", "sfdisk", "parted", "wipefs", "mkswap", "lvremove", "vgremove", "pvremove":
		return "writes to disks or partitions (" + lead + ")"
	case "apt", "apt-get", "yum", "dnf", "zypper", "apk", "pacman", "pip", "pip3", "npm", "snap", "brew":
		switch sub {
		case "install", "remove", "purge", "upgrade", "update", "autoremove", "add", "del", "uninstall", "-S", "-R", "-Syu":
			return "installs, removes or upgrades packages (" + lead + " " + sub + ")"
		}
	case "iptables", "ip6tables", "nft", "ufw", "firewall-cmd":
		return "changes the firewall (" + lead + ")"
	case "crontab":
		for _, a := range args {
			if a == "-r" || a == "-e" || !strings.HasPrefix(a, "-") {
				return "changes scheduled jobs (crontab)"
			}
		}
	case "useradd", "userdel", "usermod", "passwd", "groupadd", "groupdel", "chpasswd", "visudo":
		return "changes users, groups or passwords (" + lead + ")"
	case "docker", "podman":
		switch sub {
		case "rm", "rmi", "stop", "kill", "restart", "prune", "system", "volume", "network", "compose":
			return "changes containers (" + lead + " " + sub + ")"
		}
	case "kubectl", "helm":
		switch sub {
		case "delete", "apply", "scale", "rollout", "drain", "cordon", "replace", "patch", "edit", "uninstall", "upgrade", "install":
			return "changes the cluster (" + lead + " " + sub + ")"
		}
	case "git":
		for _, a := range args {
			if a == "push" || a == "--hard" || a == "clean" || a == "--force" || a == "-f" {
				return "changes a git repository or its remote (git " + sub + ")"
			}
		}
	case "sed", "perl":
		for _, a := range args {
			if a == "-i" || strings.HasPrefix(a, "-i") && lead == "sed" {
				return "edits files in place (" + lead + " -i)"
			}
		}
	case "tee":
		return "writes to a file (tee)"
	case "curl", "wget":
		for _, a := range args {
			if a == "-o" || a == "-O" || strings.HasPrefix(a, "--output") || a == "-X" || a == "--request" || a == "-d" || a == "--data" {
				return "downloads to a file or sends data (" + lead + ")"
			}
		}
	}
	return ""
}
