package catalog

import (
	"testing"

	"ssh-tool/internal/resolver"
)

// A catalog record whose settings keys differ only in case from the dropped
// ones, against a reader's choices kept in the local layer of the folder.
func TestDroppedKeysInAnyCase(t *testing.T) {
	for _, keys := range []string{"lower", "mixed"} {
		e := newSyncEnv(t)
		set := map[string]any{"shell_ssh": true, "confirm_open": false, "tunnel_autostart": true, "disabled": false}
		if keys == "mixed" {
			set = map[string]any{"Shell_ssh": true, "Confirm_open": false, "Tunnel_autostart": true, "Disabled": false}
		}
		conn := connRec("web", 1, "space", "web-1")
		conn["settings"] = set
		e.fs.serve(map[string]Feed{"": {Reset: true, Cursor: "c1", Items: []Item{
			up(KindFolders, folderRec("space", 1, nil, "Space")),
			up(KindConnections, conn),
		}}})
		e.sync()
		if err := e.db.SetCatalogOverride(e.cat.ID, "space", "folders",
			`{"shell_ssh":false,"confirm_open":true,"disabled":true}`); err != nil {
			t.Fatal(err)
		}
		if err := Materialise(e.db, e.cat.ID, nil); err != nil {
			t.Fatal(err)
		}
		c := e.conn("web")
		fs, _ := e.db.ListFolders()
		on, _ := resolver.ShellSSH(*c, fs)
		r := resolver.EffectiveOverrides(*c, fs)
		if on || r.ConfirmOpen == nil || !*r.ConfirmOpen || r.Disabled == nil || !*r.Disabled || r.TunnelAutostart != nil {
			t.Errorf("%s: the reader's choices are gone: shell %v, %+v", keys, on, r)
		}
	}
}
