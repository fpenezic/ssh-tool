package carry

import "testing"

func TestOnShare(t *testing.T) {
	for _, x := range []struct {
		path, home string
		ok         bool
	}{
		{`C:\Users\me\.ssh\id`, `C:\Users\me`, true}, {"/home/me/.ssh/id", "/home/me", true}, {"~/.ssh/config", "", true}, {`Z:\keys\id`, `C:\Users\me`, true},
		{`\\wsl.localhost\Debian\home\me\id`, "", true}, {`\\WSL$\Debian\x`, "", true},
		{`\\files\Home\me\id`, `\\FILES\home\me`, true}, {`\\files\other\id`, `\\files\home\me`, false},
		{`\\host\share\id`, `C:\Users\me`, false}, {"//host/share/id", "/home/me", false}, {`/\host\share`, "", false}, {" //host/share/id", "", false},
		{`\\?\UNC\host\share`, "", false}, {`\\?\UNC\other\x`, `\\?\UNC\files\home`, false}, {`\\.\pipe\x`, "", false}, {`\??\UNC\host\share\x`, "", false}, {"/??/UNC/host/share/x", "", false}, {`\\`, "", false},
	} {
		if err := OnShare(x.path, x.home); (err == nil) != x.ok {
			t.Errorf("%s with home %s: %v", x.path, x.home, err)
		}
	}
}
