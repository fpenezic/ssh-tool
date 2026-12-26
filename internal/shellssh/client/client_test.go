package client

import "testing"

func TestTypedHost(t *testing.T) {
	for in, want := range map[string]string{"app1": "app1", "ops@app1": "app1", "app1:/tmp/x": "app1", "ops@app1:x@y": "app1",
		"ssh://ops@app1:2222/": "app1", "-p": "", "/tmp/file": "", "dir/file": "dir"} {
		if got := typedHost(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
