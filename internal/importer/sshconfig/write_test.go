package sshconfig

import (
	"runtime"
	"strings"
	"testing"
)

func TestHostLinesRefused(t *testing.T) {
	for _, h := range []HostLines{
		{}, {Name: "a b"}, {Name: "web*"}, {Name: "!web"}, {Name: "-web"}, {Name: "a\nHost *"}, {Name: "u@web"}, {Name: "#web"}, {Name: "web:22"},
		{Name: "web", Address: "web.example.com:22"}, {Name: "web", Address: "$(id)"}, {Name: "web", Address: "-oProxyCommand=id"}, {Name: "web", Address: "%h"},
		{Name: "web", Address: "a\nProxyCommand id"},
		{Name: "web", User: "a\nProxyCommand id"}, {Name: "web", User: "%r"}, {Name: "web", User: "-l"}, {Name: "web", User: `a\\b`}, {Name: "web", User: "a b"},
		{Name: "web", Port: 65536}, {Name: "web", Port: -1}, {Name: "web", Key: "a\nProxyCommand id"}, {Name: "web", Key: `a"b`}, {Name: "web", Key: "My%20Key"}, {Name: "web", Key: "a%"}, {Name: "web", Key: `C:\`},
		{Name: "web", Jump: "web"}, {Name: "web", Jump: "gate:0"}, {Name: "web", Jump: "gate:ssh"}, {Name: "web", Jump: "@gate"},
		{Name: "web", Jump: "gate,none"}, {Name: "web", Jump: "2001:db8::1"}, {Name: "web", Jump: "a;id@gate"}, {Name: "web", Jump: "[2001:db8::1"}, {Name: "web", Address: "[2001:db8::1"}, {Name: "web", Jump: "ssh://gate"},
	} {
		if got, err := h.Clean(); err == nil {
			t.Errorf("%+v passed as %+v", h, got)
		}
	}
	got, err := HostLines{Name: " web ", Address: "[2001:db8::1]", User: `CORP\ana`, Jump: "a@one:22, [2001:db8::2]:22 two"}.Clean()
	if want := (HostLines{Name: "web", Address: "2001:db8::1", User: `CORP\ana`, Jump: "a@one:22,[2001:db8::2]:22,two"}); err != nil || got != want {
		t.Errorf("%+v %v", got, err)
	}
}

func TestSetAndRemoveHost(t *testing.T) {
	const text = "# top\n\nHost a\n    HostName a1\n    HostName a2\n    # about a\n    Compression yes\n\n# about b\nHost b c\n    User x\n\nHost d\n    User d\n"
	if got, want := SetHost(text, HostLines{Name: "a", User: "u"}), "# top\n\nHost a\n    User u\n    # about a\n    Compression yes\n\n# about b\nHost b c\n    User x\n\nHost d\n    User d\n"; got != want {
		t.Errorf("set:\n%s", got)
	}
	if got, want := RemoveHost(text, "a"), "# top\n\n# about b\nHost b c\n    User x\n\nHost d\n    User d\n"; got != want {
		t.Errorf("remove:\n%s", got)
	}
	if RemoveHost(text, "b") != text { // shared with c
		t.Error("b removed")
	}
	if _, ok := ReadHost(text, "b"); ok {
		t.Error("b read")
	}
	if got, want := SetHost("Host d\r\n", HostLines{Name: "e", Port: 22}), "Host d\r\n\r\nHost e\r\n    Port 22\r\n"; got != want {
		t.Errorf("%q", got)
	}
	if got, want := SetHost("\ufeffHost a\n", HostLines{Name: "a", Port: 1}), "\ufeffHost a\n    Port 1\n"; got != want {
		t.Errorf("%q", got)
	}
	for _, key := range []string{"~/.ssh/a", "~/my keys/#a", "/home/o'brien/key", "~/.ssh/%h", "My%%20Key", `C:\Users\ana\.ssh\id`} {
		got := SetHost("Host a\n    IdentityFile old\n    IdentityFile second\n", HostLines{Name: "a", Key: key})
		if h, _ := ReadHost(got, "a"); h.Key != key || !strings.HasSuffix(got, "\n    IdentityFile second\n") || strings.Contains(got, "old") {
			t.Errorf("%+v from %q", h, got)
		}
	}
	if got := SetHost("Host a\n    IdentityFile one\n    IdentityFile two\n", HostLines{Name: "a"}); got != "Host a\n" {
		t.Errorf("a cleared key leaves %q", got)
	}
	if h, ok := ReadHost(text, "a"); !ok || h.Address != "a1" {
		t.Errorf("%+v", h)
	}
}

// "ssh -l CORP\ana" goes through a shell, except on Windows.
func TestJumpHostWithADomainUser(t *testing.T) {
	_, err := HostLines{Name: "web", Jump: `CORP\ana@gate`}.Clean()
	if (err == nil) != (runtime.GOOS == "windows") {
		t.Error(err)
	}
}
