package local

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"ssh-tool/internal/shellssh/client"
)

// shellEnv adds the way to the app's connections to the environment of a
// shell. What an app started from such a shell inherited is taken out: it
// belongs to the other app.
func shellEnv(env []string, kind, shell string, req SpawnRequest) []string {
	drop := map[string]bool{client.EnvAddr: true, client.EnvToken: true, client.EnvDir: true, client.EnvConfig: true, client.EnvFront: true}
	zsh := req.RCDir != "" && kind != "wsl" && baseName(shell) == "zsh"
	path, gitSSH, wslenv, zdot := "", false, "", ""
	out := make([]string, 0, len(env)+8)
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		name := k
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(k)
		}
		switch {
		case drop[name]:
			continue
		case name == "PATH":
			path = v
			if req.PathDir != "" {
				continue
			}
		case name == "ZDOTDIR" && zsh:
			zdot = v
			continue
		case name == "GIT_SSH" || name == "GIT_SSH_COMMAND":
			gitSSH = true
		case name == "WSLENV":
			wslenv = v
			if req.WSLDir != "" && kind == "wsl" {
				continue
			}
		}
		out = append(out, e)
	}
	if len(req.Env) == 0 {
		return out
	}
	for k, v := range req.Env {
		out = append(out, k+"="+v)
	}
	if req.PathDir != "" {
		out = append(out, "PATH="+req.PathDir+string(os.PathListSeparator)+path)
	}
	if runtime.GOOS == "windows" && !gitSSH && req.PathDir != "" {
		// Git for Windows looks in its own directory first, where it has an
		// ssh. GIT_SSH and not GIT_SSH_COMMAND, which would win over a
		// core.sshCommand the user set for a repository.
		out = append(out, "GIT_SSH="+req.PathDir+`\ssh.exe`)
	}
	if zsh {
		out = append(out, "ZDOTDIR="+filepath.Join(req.RCDir, "zsh"), "SSH_TOOL_ZDOTDIR="+zdot)
	}
	if kind == "wsl" && req.WSLDir != "" {
		// "/p": the path as Linux sees it.
		add := client.EnvAddr + ":" + client.EnvToken + ":" + client.EnvDir + "/p"
		if wslenv != "" {
			add = wslenv + ":" + add
		}
		out = append(out, "WSLENV="+add)
	}
	return out
}

// wslEnter starts the shell through internal/shellssh's script, or, where the
// Windows disk is not mounted, as wsl.exe itself would. No double quotes: they
// would have to survive two command lines. An empty IFS keeps a path with
// spaces in one piece without them.
func wslEnter() []string {
	return []string{"-e", "sh", "-c", "IFS=; f=$" + client.EnvDir + "/wsl/enter; test -r $f && exec sh $f; exec ${SHELL:-/bin/sh} -l"}
}

// startFiles are the arguments that make a shell read ours, which read the
// user's. zsh finds them by ZDOTDIR (shellEnv); cmd has none.
func startFiles(shell, dir string) []string {
	switch strings.TrimSuffix(strings.ToLower(baseName(shell)), ".exe") {
	case "bash":
		return []string{"--rcfile", filepath.Join(dir, "bash"), "-i"}
	case "fish":
		return []string{"-C", `source "$` + client.EnvDir + `/rc/fish"`}
	case "powershell", "pwsh":
		return []string{"-NoExit", "-Command", powershellNames}
	}
	return nil
}

// powershellNames runs after the profile, and puts our directory in front of
// what that made of PATH. It goes on the command line and not in a file, which the
// execution policy may refuse. No double quotes, they would need escaping. When
// no name fits, PowerShell completes files as always.
const powershellNames = `$env:PATH = $env:SSH_TOOL_SHELL_FRONT + [IO.Path]::PathSeparator + $env:PATH; try { Register-ArgumentCompleter -Native -CommandName ssh,scp,sftp -ScriptBlock { param($word) ` +
	`$at = $word.LastIndexOf('@') + 1; $before = $word.Substring(0, $at); $name = $word.Substring($at); ` +
	`Get-Content -LiteralPath (Join-Path $env:SSH_TOOL_SHELL_DIR 'rc/names') -Encoding UTF8 -ErrorAction SilentlyContinue | ` +
	`Where-Object { $_ -and $_.StartsWith($name, 'OrdinalIgnoreCase') } | ForEach-Object { $before + $_ } } } catch { }`
