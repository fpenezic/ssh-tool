//go:build !android && !ios

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// editorCall is how an editor is asked for a file at a line. terminal: it
// needs one to run in.
type editorCall struct {
	argv     []string
	terminal bool
}

// Editors by how they take the line.
var (
	colonEditors    = []string{"subl", "zed", "zeditor"}                                // file:line
	gotoEditors     = []string{"code", "code-insiders", "codium", "vscodium", "cursor"} // -g file:line
	plusEditors     = []string{"gedit", "gvim", "xed", "pluma"}                         // +line file
	terminalEditors = []string{"nvim", "vim", "vi", "nano", "micro", "emacs"}
)

// editorArgs is the call of a known editor, nil for another one.
func editorArgs(program, path string, line int) *editorCall {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(program)), ".exe")
	n := strconv.Itoa(line)
	switch {
	case slices.Contains(gotoEditors, name):
		return &editorCall{argv: []string{program, "-g", path + ":" + n}}
	case slices.Contains(colonEditors, name):
		return &editorCall{argv: []string{program, path + ":" + n}}
	case slices.Contains(plusEditors, name):
		return &editorCall{argv: []string{program, "+" + n, path}}
	case name == "kate", name == "mousepad":
		return &editorCall{argv: []string{program, "-l", n, path}}
	case name == "notepad++":
		return &editorCall{argv: []string{program, "-n" + n, path}}
	case slices.Contains(terminalEditors, name):
		return &editorCall{argv: []string{program, "+" + n, path}, terminal: true}
	}
	return nil
}

// editorProgram is the program of $EDITOR without its options ("code --wait"):
// their call is ours. A path with spaces stands in quotes or is all there is.
func editorProgram(v string, find func(string) (string, error)) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if q := v[0]; q == '"' || q == '\'' {
		if end := strings.IndexByte(v[1:], q); end >= 0 {
			return v[1 : 1+end]
		}
	}
	if _, err := find(v); err == nil {
		return v
	}
	return strings.Fields(v)[0]
}

// editorFor picks the user's editor ($VISUAL, $EDITOR), else a window editor
// that is installed, else one for a terminal. find is exec.LookPath, getenv
// os.Getenv.
func editorFor(goos, path string, line int, find func(string) (string, error), getenv func(string) string) *editorCall {
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if prog := editorProgram(getenv(v), find); prog != "" {
			if p, err := find(prog); err == nil {
				// Not one for a terminal on Windows: cmd would read the path
				// for its own special characters.
				if c := editorArgs(p, path, line); c != nil && (goos != "windows" || !c.terminal) {
					return c
				}
			}
		}
	}
	var try []string
	if goos == "windows" {
		// The programs themselves: what PATH has for VS Code is a batch file,
		// and those do not take a path with special characters safely.
		for _, dir := range []string{"LOCALAPPDATA", "ProgramFiles", "ProgramFiles(x86)"} {
			root := getenv(dir)
			if root == "" {
				continue
			}
			if dir == "LOCALAPPDATA" {
				root = filepath.Join(root, "Programs")
			}
			try = append(try, filepath.Join(root, "Microsoft VS Code", "Code.exe"), filepath.Join(root, "VSCodium", "VSCodium.exe"),
				filepath.Join(root, "Notepad++", "notepad++.exe"))
		}
	} else {
		try = slices.Concat(gotoEditors, []string{"subl", "zeditor"})
		if goos == "linux" { // on a Mac, xed is a tool of Xcode
			try = append(append(try, "kate", "mousepad"), plusEditors...)
		} else {
			try = append(try, "zed")
		}
	}
	for _, name := range try {
		if p, err := find(name); err == nil {
			return editorArgs(p, path, line)
		}
	}
	switch goos {
	case "windows": // takes no line
		return &editorCall{argv: []string{"notepad.exe", path}}
	case "darwin":
		return &editorCall{argv: []string{"open", "-t", path}}
	}
	for _, name := range terminalEditors {
		if p, err := find(name); err == nil {
			return editorArgs(p, path, line)
		}
	}
	return nil
}

// openAtLine opens a text file in the user's editor, at a line where the
// editor takes one. Never by what the system does with the file: that could
// run it.
func openAtLine(path string, line int) error {
	c := editorFor(runtime.GOOS, path, line, exec.LookPath, os.Getenv)
	if c == nil {
		return errors.New("no text editor found; set $VISUAL or $EDITOR to one")
	}
	if c.terminal {
		return launchInSystemTerminal(c.argv)
	}
	cmd := exec.Command(c.argv[0], c.argv[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
