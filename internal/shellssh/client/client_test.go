package client

import (
	"strings"
	"testing"
)

func TestTypedHost(t *testing.T) {
	for in, want := range map[string]string{"app1": "app1", "ops@app1": "app1", "app1:/tmp/x": "app1", "ops@app1:x@y": "app1", `CORP\ana@app1:/x`: "app1",
		"ssh://ops@app1:2222/": "app1", "/tmp/file": "", "dir/file": "dir"} {
		if got := typedHost(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestTargets(t *testing.T) {
	for in, want := range map[string]string{
		"ssh app1 cat app2": "app1", "ssh -p 22 -tt ops@app1 x": "ops@app1", "ssh -J gw -vp 22 app1": "app1", "ssh -oUser=x -- app1": "app1", "ssh -V": "",
		"scp -P 22 app1 app2:/tmp": "app2:/tmp", "scp -r aa:/x bb:/y": "aa:/x bb:/y", "scp -- -oProxyJump=gw app1:/x": "app1:/x", "sftp -b app2 app1": "app1",
		"scp -p app1:/x .": "app1:/x", "sftp -p app1": "app1", "sftp -s x app1": "app1", "scp ./a:b app1:/tmp": "app1:/tmp", `scp x CORP\ana@app1:/tmp`: `CORP\ana@app1:/tmp`,
	} {
		f := strings.Fields(in)
		typed, _ := targets(f[0], f[1:])
		if got := strings.Join(typed, " "); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestTargetsOptions(t *testing.T) {
	_, opts := targets("ssh", strings.Fields("-vJ gw -p 22 -oHostName=x -F conf app1 -o Port=1 cmd -o no"))
	if got := strings.Join(opts, " "); got != "-J gw -o HostName=x -F conf -o Port=1" {
		t.Error(got)
	}
}
