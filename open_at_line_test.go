//go:build !android && !ios

package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestEditorFor(t *testing.T) {
	const file = "/home/u/.ssh/config d"
	have := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			if slices.Contains(names, n) {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("none")
		}
	}
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	for _, c := range []struct {
		name string
		find func(string) (string, error)
		env  map[string]string
		want string
		term bool
	}{
		{"own editor first, without its options", have("code", "vim"), map[string]string{"EDITOR": "vim -u x"}, "/usr/bin/vim|+7|" + file, true},
		{"a quoted path", have("my vim/vim"), map[string]string{"EDITOR": `"my vim/vim" -u x`}, "/usr/bin/my vim/vim|+7|" + file, true},
		{"visual before editor", have("kate", "vim"), map[string]string{"EDITOR": "vim", "VISUAL": "kate"}, "/usr/bin/kate|-l|7|" + file, false},
		{"unknown one passed over", have("ed", "code"), map[string]string{"EDITOR": "ed"}, "/usr/bin/code|-g|" + file + ":7", false},
		{"a window before a terminal", have("nano", "gedit"), nil, "/usr/bin/gedit|+7|" + file, false},
		{"terminal as the last", have("nano"), nil, "/usr/bin/nano|+7|" + file, true},
	} {
		got := editorFor("linux", file, 7, c.find, env(c.env))
		if got == nil || strings.Join(got.argv, "|") != c.want || got.terminal != c.term {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
	}
	if got := editorFor("linux", file, 7, have(), env(nil)); got != nil {
		t.Errorf("nothing installed: %+v", got)
	}
	if got := editorFor("darwin", file, 7, have("xed", "vim"), env(nil)); got == nil || got.argv[0] != "open" {
		t.Errorf("a Mac with Xcode's xed: %+v", got)
	}
	if got := editorFor("linux", file, 7, have("zed", "vim"), env(nil)); got == nil || got.argv[0] != "/usr/bin/vim" {
		t.Errorf("linux with the zed of ZFS: %+v", got)
	}
	if got := editorFor("windows", `C:\Users\u\.ssh\config`, 7, have(), env(nil)); got == nil || got.argv[0] != "notepad.exe" {
		t.Errorf("windows without an editor: %+v", got)
	}
}
