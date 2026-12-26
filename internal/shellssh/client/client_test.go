package client

import (
	"strings"
	"testing"
)

func TestTypedHost(t *testing.T) {
	for in, want := range map[string]string{"app1": "app1", "ops@app1": "app1", "app1:/tmp/x": "app1", "ops@app1:x@y": "app1",
		"ssh://ops@app1:2222/": "app1", "/tmp/file": "", "dir/file": "dir"} {
		if got := typedHost(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestTargets(t *testing.T) {
	for in, want := range map[string]string{
		"ssh app1 cat app2": "app1", "ssh -p 22 -tt ops@app1 x": "ops@app1", "ssh -J gw -vp 22 app1": "app1", "ssh -oUser=x -- app1": "app1", "ssh -V": "",
		"scp -P 22 app1 app2:/tmp": "app2:/tmp", "scp -r a:/x b:/y": "a:/x b:/y", "sftp -b app2 app1": "app1",
	} {
		f := strings.Fields(in)
		if got := strings.Join(targets(f[0], f[1:]), " "); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
