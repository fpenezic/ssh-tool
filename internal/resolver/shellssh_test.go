package resolver

import (
	"testing"

	"ssh-tool/internal/store"
)

func TestShellSSH(t *testing.T) {
	yes, no := true, false
	in := func(s store.InheritableSettings) store.InheritableSettings { return s }
	on, off := in(store.InheritableSettings{ShellSSH: &yes}), in(store.InheritableSettings{ShellSSH: &no})
	sens, open := in(store.InheritableSettings{Sensitive: &yes}), in(store.InheritableSettings{Sensitive: &no})
	both := in(store.InheritableSettings{Sensitive: &yes, ShellSSH: &yes})
	none := store.InheritableSettings{}
	for name, c := range map[string]struct {
		outer, inner, conn store.InheritableSettings
		want               bool
	}{
		"nothing set":                          {none, none, none, true},
		"switched off above":                   {off, none, none, false},
		"off above, on here":                   {off, none, on, true},
		"sensitive":                            {none, sens, none, false},
		"sensitive and switched on there":      {none, both, none, true},
		"sensitive inside one switched on":     {on, sens, none, false},
		"switched on inside a sensitive one":   {sens, on, none, true},
		"opted out of sensitive":               {sens, none, open, true},
		"sensitive itself in one switched on":  {on, none, sens, false},
		"opted out of sensitive, off above it": {off, sens, open, false},
	} {
		outer, inner := "o", "i"
		folders := []store.Folder{{ID: outer, Settings: c.outer}, {ID: inner, ParentID: &outer, Settings: c.inner}}
		if got, _ := ShellSSH(store.Connection{FolderID: &inner, Overrides: c.conn}, folders); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
		// Taken out of its folders (kept from a catalog, saved from an
		// inventory) it stays what it was.
		flat := store.Connection{Overrides: EffectiveOverrides(store.Connection{FolderID: &inner, Overrides: c.conn}, folders)}
		if got, _ := ShellSSH(flat, nil); got != c.want {
			t.Errorf("%s, outside its folders: %v", name, got)
		}
		top := []store.Folder{{ID: inner, Settings: EffectiveFolderSettings(inner, folders)}}
		if got, _ := ShellSSH(store.Connection{FolderID: &inner, Overrides: c.conn}, top); got != c.want {
			t.Errorf("%s, with only its folder: %v", name, got)
		}
	}
}
