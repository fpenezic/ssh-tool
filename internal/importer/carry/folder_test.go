package carry

import (
	"testing"

	"ssh-tool/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestSameJump(t *testing.T) {
	link := func(id string, via *store.JumpHostSpec) *store.JumpHostSpec {
		return &store.JumpHostSpec{ConnectionID: &id, Hostname: id, Via: via}
	}
	host := func(h string, port *uint16, user *string) *store.JumpHostSpec {
		return &store.JumpHostSpec{Hostname: h, Port: port, Username: user}
	}
	chain := func(s *store.JumpHostSpec) *store.JumpHostOverride {
		return &store.JumpHostOverride{Kind: "chain", Chain: s}
	}
	withKey := link("a", nil)
	withKey.AuthRef = ptr("k")
	for name, c := range map[string]struct {
		folder, own *store.JumpHostOverride
		want        bool
	}{
		"none on the folder": {nil, chain(link("a", nil)), false},
		"no jump at all":     {&store.JumpHostOverride{Kind: "none"}, chain(link("a", nil)), false},
		"same link":          {chain(link("a", nil)), chain(link("a", nil)), true},
		"folder has a login": {chain(withKey), chain(link("a", nil)), true},
		"another link":       {chain(link("b", nil)), chain(link("a", nil)), false},
		"longer":             {chain(link("a", link("b", nil))), chain(link("a", nil)), false},
		"shorter":            {chain(link("a", nil)), chain(link("a", link("b", nil))), false},
		"port 22 is none":    {chain(host("GW", ptr(uint16(22)), nil)), chain(host("gw", nil, nil)), true},
		"another port":       {chain(host("gw", ptr(uint16(2222)), nil)), chain(host("gw", nil, nil)), false},
		"another user":       {chain(host("gw", nil, ptr("x"))), chain(host("gw", nil, nil)), false},
		"link and address":   {chain(link("a", nil)), chain(host("a", nil, nil)), false},
	} {
		if got := sameJump(c.folder, c.own); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
