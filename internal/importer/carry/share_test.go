package carry

import "testing"

func TestOnShare(t *testing.T) {
	for _, x := range []struct {
		vol, home string
		ok        bool
	}{
		{"", "", true}, {"C:", "C:", true}, {"Z:", "C:", true}, {`\\files\home`, `\\FILES\home`, true},
		{`\\host\share`, "C:", false}, {`\\?\UNC\host\share`, "C:", false}, {`\\.\pipe`, "C:", false}, {`\\other\home`, `\\files\home`, false},
	} {
		if err := onShare(x.vol, x.home, "x"); (err == nil) != x.ok {
			t.Errorf("%s with home on %s: %v", x.vol, x.home, err)
		}
	}
}
