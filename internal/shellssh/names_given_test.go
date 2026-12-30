package shellssh

import (
	"slices"
	"strings"
	"testing"
)

// Whoever names a host in an inventory or a catalog gets no name that means
// something else already.
func TestGivenNames(t *testing.T) {
	const why = "is marked Sensitive"
	vms := []string{"vms"}
	n := buildNames([]Entry{
		{ID: "own", Name: "app.example.com", Address: "192.0.2.1"},
		{ID: "left", Name: "prod-db", Why: why},
		{ID: "a", Name: "github.com", Folders: vms, Given: true, Address: "192.0.2.7"},
		{ID: "b", Name: "203.0.113.7", Folders: vms, Given: true, Address: "192.0.2.7"},
		{ID: "c", Name: "123", Folders: vms, Given: true, Address: "192.0.2.7"},
		{ID: "d", Name: "Prod DB", Folders: vms, Given: true, Address: "192.0.2.7"},
		{ID: "e", Name: "app.example.com", Folders: vms, Given: true, Address: "192.0.2.7"},
		{ID: "web", Name: "web1", Folders: vms, Given: true, Address: "192.0.2.8"},
		{ID: "dns", Name: "Host.example.com", Folders: vms, Given: true, Address: "host.example.com"},
	})
	for _, name := range []string{"github.com", "203.0.113.7", "123", "0.0.0.123", "prod-db"} {
		if e, err := n.find(name); err == nil || slices.Contains(n.patterns, name) {
			t.Errorf("%s goes to %q", name, e.ID)
		}
	}
	for name, id := range map[string]string{"app.example.com": "own", "web1": "web", "host.example.com": "dns",
		"github.com.vms": "a", "prod-db.vms": "d", "app.example.com.vms": "e", "203.0.113.7.vms": "b"} {
		if e, err := n.find(name); err != nil || e.ID != id {
			t.Errorf("%s: %q %v, want %s", name, e.ID, err, id)
		}
	}
	if n.out["prod-db"] != why || !strings.Contains(n.out["github.com"], "github.com.vms") || n.out["app.example.com"] != "" {
		t.Errorf("reasons: %q", n.out)
	}
	if o := n.offer(); !slices.Contains(o, "github.com.vms") || slices.Contains(o, "github.com") || !slices.Contains(o, "web1") {
		t.Errorf("offered: %q", o)
	}
	if got := NameFor([]Entry{{ID: "a", Name: "github.com", Folders: vms, Given: true, Address: "192.0.2.7"}}, "a"); got != "github.com.vms" {
		t.Errorf("name to type: %q", got)
	}
	// One without a name to type is not an error, and not somebody else's.
	if got := NameFor([]Entry{{ID: "a", Name: "github.com", Given: true}}, "a"); got != "" {
		t.Errorf("no folder: %q", got)
	}
}

// ssh gives up on a list with a name of 1023 bytes.
func TestOverlongNames(t *testing.T) {
	long := strings.Repeat("x", 1100)
	n := buildNames([]Entry{{ID: "1", Name: long, Folders: []string{"a"}}, {ID: "2", Name: "web1", Folders: []string{long}},
		{ID: "3", Name: long + "-", Why: "is disabled"}, {ID: "4", Name: long, Given: true, Folders: []string{"b"}}})
	for _, p := range append(slices.Clone(n.patterns), n.outNames()...) {
		if len(p) > aliasMax+1 {
			t.Errorf("a name of %d bytes", len(p))
		}
	}
	if e, err := n.find("web1"); err != nil || e.ID != "2" {
		t.Errorf("web1: %v", err)
	}
	if NameFor([]Entry{{ID: "1", Name: long}}, "1") != "" {
		t.Error("a name nobody can use is offered")
	}
}

func TestPlain(t *testing.T) {
	if got := plain("a\x1b]52;c;eA==\x07b\u202ec\r\nd č"); got != "a]52;c;eA==bc\nd č" {
		t.Errorf("%q", got)
	}
}

// An entry that has only the loose form of its name, and shares it.
func TestSharedLooseNameOfGiven(t *testing.T) {
	n := buildNames([]Entry{{ID: "l", Name: "a b", Why: "is disabled"}, {ID: "1", Name: "a - b", Given: true}, {ID: "2", Name: "a - b", Given: true}})
	if _, err := n.find("a---b"); err == nil {
		t.Error("two entries, one found")
	}
}

// A catalog names its folders too; the one it hangs on has the user's name.
func TestGivenFolderNames(t *testing.T) {
	cat := func(id, name string, folders ...string) Entry {
		return Entry{ID: id, Name: name, Folders: append([]string{"Mine", "Team"}, folders...), Given: true, GivenFolders: len(folders), Address: "192.0.2.7"}
	}
	n := buildNames([]Entry{cat("1", "github", "com"), cat("2", "10.0.0", "1"), cat("3", "app1", "()", "alder"), cat("4", "app1", "birch")})
	for _, name := range []string{"github.com", "10.0.0.1", "app1.alder"} {
		if e, err := n.find(name); err == nil {
			t.Errorf("%s goes to %s", name, e.ID)
		}
	}
	for name, id := range map[string]string{"github": "1", "github.com.team": "1", "10.0.0.1.team": "2", "app1.alder.team": "3", "app1.birch.team.mine": "4"} {
		if e, err := n.find(name); err != nil || e.ID != id {
			t.Errorf("%s: %q %v", name, e.ID, err)
		}
	}
}

// Two hosts of one inventory with one name, of which one is left out: the other
// has it when the user picked it, and not by being in the list. A host from
// elsewhere does not get it.
func TestSameNameInOneInventory(t *testing.T) {
	vm := func(id, source, why string) Entry {
		return Entry{ID: id, Name: "web", Folders: []string{"vms"}, Given: true, Address: "192.0.2.7", Source: source, Why: why, Picked: why == ""}
	}
	listed := vm("in", "a", "")
	listed.Picked = false
	for name, c := range map[string]struct {
		es   []Entry
		want string
	}{
		"one inventory":        {[]Entry{vm("in", "a", ""), vm("out", "a", "is Off")}, "in"},
		"not picked":           {[]Entry{listed, vm("out", "a", "is Off")}, ""},
		"another inventory":    {[]Entry{vm("in", "b", ""), vm("out", "a", "is Off")}, ""},
		"left out in both":     {[]Entry{vm("in", "a", ""), vm("out", "a", "is Off"), vm("out2", "b", "is Off")}, ""},
		"a connection's name":  {[]Entry{vm("in", "a", ""), {ID: "own", Name: "web", Why: "is Off"}}, ""},
		"a catalog and no one": {[]Entry{vm("in", "", ""), vm("out", "", "is Off")}, ""},
	} {
		e, err := buildNames(c.es).find("web")
		if (err == nil) != (c.want != "") || e.ID != c.want {
			t.Errorf("%s: %q %v", name, e.ID, err)
		}
	}
}
