package local

import (
	"os"
	"slices"
	"testing"

	"ssh-tool/internal/shellssh/client"
)

func TestShellEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HOME=/h", client.EnvToken + "=old", "WSLENV=A:B"}
	got := shellEnv(base, "bash", "/bin/bash", SpawnRequest{})
	if !slices.Equal(got, []string{"PATH=/usr/bin", "HOME=/h", "WSLENV=A:B"}) {
		t.Errorf("switched off: %q", got)
	}
	req := SpawnRequest{Env: map[string]string{client.EnvToken: "new"}, PathDir: "/d", WSLDir: "/d/wsl"}
	got = shellEnv(base, "bash", "/bin/bash", req)
	for _, want := range []string{"PATH=/d" + string(os.PathListSeparator) + "/usr/bin", client.EnvToken + "=new", "WSLENV=A:B"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %s in %q", want, got)
		}
	}
	if slices.Contains(got, client.EnvToken+"=old") {
		t.Errorf("another app's token: %q", got)
	}
	if got = shellEnv(base, "wsl", "wsl.exe", req); !slices.Contains(got, "WSLENV=A:B:"+client.EnvAddr+":"+client.EnvToken+":"+client.EnvDir+"/p") {
		t.Errorf("wsl: %q", got)
	}
}
