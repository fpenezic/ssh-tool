package store

import (
	"strings"
	"testing"
)

// The command as it was shipped is put right, one the user changed is not.
func TestLoadDefaultSnippetsFixesTail(t *testing.T) {
	db := openTestDB(t)
	old := "tail -f ${path:-/var/log/syslog}"
	a, err := db.CreateSnippet(SnippetInput{Name: "Tail a log", Body: old})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := db.CreateSnippet(SnippetInput{Name: "My tail", Body: old})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := db.LoadDefaultSnippets(); err != nil {
			t.Fatal(err)
		}
	}
	all, err := db.ListSnippets(nil)
	if err != nil {
		t.Fatal(err)
	}
	defaults := map[string]bool{}
	for _, s := range DefaultSnippets() {
		defaults[s.Name+"\x00"+s.Body] = true
	}
	for old, body := range shippedBefore {
		name, _, _ := strings.Cut(old, "\x00")
		if defaults[old] || !defaults[name+"\x00"+body] {
			t.Errorf("%q is replaced by something that is not shipped", old)
		}
	}
	tails := 0
	for _, s := range all {
		if s.Name == "Tail a log" {
			tails++
			if s.ID != a.ID || s.Body != "tail -f ${path:/var/log/syslog}" {
				t.Errorf("%+v", s)
			}
		}
		if s.ID == mine.ID && s.Body != old {
			t.Errorf("the user's own was changed: %q", s.Body)
		}
	}
	if tails != 1 {
		t.Errorf("%d of them", tails)
	}
}
