// Package client is the part of the local shell's ssh that runs outside the
// app: as ssh.exe, scp.exe and sftp.exe on Windows, and as the ProxyCommand
// that joins the real ssh to the app on every platform. It is kept small and
// free of the app's packages, since a script may start it hundreds of times.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// What a shell gets from the app, and hands on to what runs in it.
const (
	EnvAddr   = "SSH_TOOL_SHELL_ADDR"
	EnvToken  = "SSH_TOOL_SHELL_TOKEN"
	EnvDir    = "SSH_TOOL_SHELL_DIR"
	EnvConfig = "SSH_TOOL_SHELL_CONFIG"
	// EnvFront is the directory that stands in front of PATH, for the start
	// files of the shell (EnvDir/rc), which put it there after the user's own.
	EnvFront = "SSH_TOOL_SHELL_FRONT"

	// Hello opens a connection: Hello, the token and the name, on one line.
	Hello = "SSHTOOL1"
	// ProxyFlag starts a program as the way to the app: ProxyFlag <name> <port>.
	ProxyFlag = "--shell-proxy"
	// Marker is a file in every directory of ours that stands in front of a
	// PATH: what is in there is never the real program, whichever app put it.
	Marker = ".ssh-tool-shell"
	// LeftOutFile, in EnvDir, has a line for each name of the tree that this
	// shell may not use: the name, a space, and why.
	LeftOutFile = "left-out"
	// LeftOut is the script that reads it where ssh is not started by Shim.
	LeftOut = "ssh-tool-left-out"
	// MaxLine bounds either side's first line.
	MaxLine = 4096
)

// Shim runs the real program called name (ssh, scp, sftp) with the app's
// config, and returns its exit code. ownDir is where the shim itself is.
func Shim(name, ownDir string) int {
	real := findReal(name, ownDir)
	if real == "" {
		fmt.Fprintf(os.Stderr, "ssh-tool: there is no %s program on this computer\n", name)
		return 127
	}
	args := os.Args[1:]
	if c := os.Getenv(EnvConfig); c != "" {
		if _, err := os.Stat(c); err == nil {
			args = append([]string{"-F", c}, args...)
		}
	}
	// Ctrl+C is for the real program; this one waits for it.
	signal.Notify(make(chan os.Signal, 8), os.Interrupt)
	cmd := exec.Command(real, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		if code == 255 || code != 0 && name != "ssh" { // ssh: also the command's own
			typed, opts := targets(name, os.Args[1:])
			leftOut(typed, opts, ownDir)
		}
		return code
	}
	fmt.Fprintf(os.Stderr, "ssh-tool: %s could not be started: %v\n", real, err)
	return 126
}

// leftOut says why a name of the tree that was typed does not work here, when
// nothing else knows the name either.
func leftOut(typed, opts []string, ownDir string) {
	b, err := os.ReadFile(filepath.Join(os.Getenv(EnvDir), LeftOutFile))
	if err != nil {
		return
	}
	why := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if n, w, ok := strings.Cut(l, " "); ok {
			why[n] = w
		}
	}
	for _, a := range typed {
		if n := typedHost(a); why[strings.ToLower(n)] != "" && !known(n, opts, ownDir) {
			fmt.Fprintf(os.Stderr, "ssh-tool: %s %s\n", n, why[strings.ToLower(n)])
			return
		}
	}
}

// valued are the options that take a value.
var valued = map[string]string{
	"ssh":  "BbcDEeFIiJLlmOoPpQRSWw",
	"scp":  "cDFiJloPSX",
	"sftp": "BbcDFiJloPRSsX",
}

// targets are the arguments of a call to name that can be a server: not what
// belongs to an option, nor the command ssh is to run there. opts are those
// options that decide where ssh goes.
func targets(name string, args []string) (out, opts []string) {
	over := false // after "--" nothing is an option
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" && !over {
			over = true
			continue
		}
		if len(a) > 1 && a[0] == '-' && !over {
			if at := strings.IndexAny(a[1:], valued[name]); at >= 0 {
				o, v := a[1+at], a[2+at:]
				if v == "" && i+1 < len(args) {
					i++
					v = args[i]
				}
				if strings.IndexByte("FJo", o) >= 0 {
					opts = append(opts, "-"+string(o), v)
				}
			}
			continue
		}
		if name == "scp" && !remote(a) {
			continue
		}
		if name != "scp" && len(out) > 0 {
			break // ssh takes options after the server too, up to the command
		}
		out = append(out, a)
	}
	return out, opts
}

// remote: scp takes the argument for one on a server, not for a file here.
func remote(a string) bool {
	at := strings.IndexByte(a, ':')
	return strings.HasPrefix(a, "scp://") || at > 0 && !strings.Contains(a[:at], "/") && !(runtime.GOOS == "windows" && at == 1)
}

// typedHost is the server in user@server, server:/path and the like.
func typedHost(arg string) string {
	for _, scheme := range []string{"ssh://", "scp://", "sftp://"} {
		arg = strings.TrimPrefix(arg, scheme)
	}
	arg, _, _ = strings.Cut(arg, ":")
	arg, _, _ = strings.Cut(arg, "/")
	return arg[strings.LastIndexByte(arg, '@')+1:]
}

// known: the user's own config, or an option that was typed, gives the host an address that exists, or a way
// in on which another machine looks the name up.
func known(host string, opts []string, ownDir string) bool {
	real := findReal("ssh", ownDir)
	if real == "" {
		return true
	}
	out, err := exec.Command(real, slices.Concat([]string{"-F", os.Getenv(EnvConfig)}, opts, []string{"-G", host})...).Output()
	if err != nil {
		return true
	}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "proxyjump", "proxycommand":
			return true
		case "hostname":
			host = v
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = net.DefaultResolver.LookupHost(ctx, host)
	return err == nil
}

func findReal(name, ownDir string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	own, _ := os.Stat(ownDir)
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if root := os.Getenv("SystemRoot"); runtime.GOOS == "windows" && root != "" {
		// Windows' own first: with the ssh of Git for Windows, Ctrl+C in a
		// terminal ends the connection (its sh.exe stands in between).
		dirs = append([]string{filepath.Join(root, "System32", "OpenSSH")}, dirs...)
	}
	for _, d := range dirs {
		if !filepath.IsAbs(d) {
			continue
		}
		if st, err := os.Stat(d); err != nil || (own != nil && os.SameFile(st, own)) {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, Marker)); err == nil {
			continue
		}
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// ProxyArgs is Proxy with what follows ProxyFlag on a command line.
func ProxyArgs(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "ssh-tool: "+ProxyFlag+" takes a name and a port")
		return 2
	}
	return Proxy(args[0], args[1])
}

// Proxy joins stdin and stdout to the app for the server called host. port is
// what was typed, or the one the config has for none.
func Proxy(host, port string) int {
	// Ctrl+C reaches every program of a console; this one ends with ssh.
	signal.Ignore(os.Interrupt)
	addr, token := os.Getenv(EnvAddr), os.Getenv(EnvToken)
	if addr == "" || token == "" {
		fmt.Fprintln(os.Stderr, "ssh-tool: this works only in a local shell opened in ssh-tool")
		return 1
	}
	c, err := Dial(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ssh-tool: the app does not answer. If it was restarted, open a new local shell.")
		return 1
	}
	defer c.Close()
	if err := greet(c, token, host, port); err != nil {
		fmt.Fprintln(os.Stderr, "ssh-tool:", err)
		return 1
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(c, os.Stdin); done <- struct{}{} }()
	go func() { _, _ = io.Copy(os.Stdout, c); done <- struct{}{} }()
	<-done
	return 0
}

func greet(c net.Conn, token, host, port string) error {
	if strings.ContainsAny(host+port, " \r\n") || len(host) > 1024 {
		return errors.New("not a name of a connection")
	}
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := fmt.Fprintf(c, "%s %s %s %s\n", Hello, token, host, port); err != nil {
		return err
	}
	line, err := ReadLine(c)
	if err != nil {
		return errors.New("the app closed the connection")
	}
	_ = c.SetDeadline(time.Time{})
	if line == "OK" {
		return nil
	}
	return errors.New(strings.TrimPrefix(line, "ERR "))
}

// ReadLine reads up to a newline and not a byte further: what follows belongs
// to ssh.
func ReadLine(r io.Reader) (string, error) {
	b, one := make([]byte, 0, 128), make([]byte, 1)
	for len(b) < MaxLine {
		if _, err := io.ReadFull(r, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return string(b), nil
		}
		b = append(b, one[0])
	}
	return "", errors.New("line too long")
}
