package resolver

import "ssh-tool/internal/store"

// ShellSSH reports whether ssh in the app's local shell may go to conn: what
// is set on it or on the nearest folder that says, else yes. Sensitive counts
// as a No of the place it is set on, so one marked Sensitive inside a folder
// that is switched on stays off until it is switched on itself.
func ShellSSH(conn store.Connection, folders []store.Folder) bool {
	chain := ancestorChain(conn.FolderID, folders)
	layers := []store.InheritableSettings{conn.Overrides}
	for i := len(chain) - 1; i >= 0; i-- {
		layers = append(layers, chain[i].Settings)
	}
	sensitive := true // still to be found: a nearer "not sensitive" settles it
	for _, l := range layers {
		if l.ShellSSH != nil {
			return *l.ShellSSH
		}
		if sensitive && l.Sensitive != nil {
			if *l.Sensitive {
				return false
			}
			sensitive = false
		}
	}
	return true
}
