package main

import "testing"

func TestForwardPageURL(t *testing.T) {
	for in, want := range map[string]string{
		"": "", " https://a.example.com/x ": "https://a.example.com/x", "127.0.0.1:8080/x": "http://127.0.0.1:8080/x",
		"--switch=1": "http://--switch=1", "HTTP://h/": "HTTP://h/",
		"localhost:8080/login?next=https://a.example.com/": "http://localhost:8080/login?next=https://a.example.com/",
	} {
		if got, err := forwardPageURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`file:///c:/x.exe`, "custom://run", "https://", `\\host\share\x.exe` + "://", "javascript://x/%0aalert(1)"} {
		if got, err := forwardPageURL(in); err == nil {
			t.Errorf("%q opens as %q", in, got)
		}
	}
	// No scheme: whatever it is, it is a web address then.
	if got, err := forwardPageURL(`C:\x.exe`); err == nil && got[:7] != "http://" {
		t.Errorf("a path stays %q", got)
	}
}
