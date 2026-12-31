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
		set := map[string]any{"shell_ssh": true, "confirm_open": false, "tunnel_autostart": true, "disabled": false, "llm_sudo": true}
		if keys == "mixed" {
			set = map[string]any{"Shell_ssh": true, "Confirm_open": false, "Tunnel_autostart": true, "Disabled": false, "Llm_sudo": true}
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
		if on || r.ConfirmOpen == nil || !*r.ConfirmOpen || r.Disabled == nil || !*r.Disabled || r.TunnelAutostart != nil || r.LlmSudo != nil {
			t.Errorf("%s: the reader's choices are gone: shell %v, %+v", keys, on, r)
		}
	}
}

// The same below the top level: a reference goes through its slot or not at all.
func TestNestedKeysInAnyCase(t *testing.T) {
	tr := &translator{}
	for _, raw := range []string{
		`{"jump_host":{"Kind":"chain","chain":{"hostname":"x","auth_ref":"id"}}}`,
		`{"jump_host":{"kind":"chain","chain":{"hostname":"x","Auth_ref":"id","Connection_id":"id"}}}`,
		`{"jump_host":{"kind":"chain","hostname":"x","Auth_ref":"id"}}`,
		`{"jump_host":{"kind":"chain","chain":{"hostname":"x","via":{"hostname":"y","AUTH_REF":"id"}}}}`,
		`{"db_targets":[{"id":"1","Credential_ref":"id"}]}`,
	} {
		s, err := tr.translate([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if s.JumpHost != nil {
			for h := s.JumpHost.Chain; h != nil; h = h.Via {
				if h.AuthRef != nil || h.ConnectionID != nil {
					t.Errorf("%s: a reference got through: %+v", raw, h)
				}
			}
		}
		for _, d := range s.DbTargets {
			if d.CredentialRef != nil {
				t.Errorf("%s: a reference got through", raw)
			}
		}
	}
}
