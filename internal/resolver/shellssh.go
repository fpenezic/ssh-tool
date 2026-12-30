package resolver

import "ssh-tool/internal/store"

// ShellSSH reports whether ssh in the app's local shell may go to conn: what
// is set on it or on the nearest folder that says, else yes. Sensitive counts
// as a No of the place it is set on, so one marked Sensitive inside a folder
// that is switched on stays off until it is switched on itself. forSensitive: it
// is off for that reason.
func ShellSSH(conn store.Connection, folders []store.Folder) (on, forSensitive bool) {
	layers := shellLayers(conn, folders)
	sensitive := true // still to be found: a nearer "not sensitive" settles it
	for _, l := range layers {
		if l.ShellSSH != nil {
			return *l.ShellSSH, false
		}
		if sensitive && l.Sensitive != nil {
			if *l.Sensitive {
				return false, true
			}
			sensitive = false
		}
	}
	return true, false
}

// ShellSSHPicked reports whether the yes of ShellSSH was set, on conn or on a
// folder, and is not just what holds when nobody says anything.
func ShellSSHPicked(conn store.Connection, folders []store.Folder) bool {
	for _, l := range shellLayers(conn, folders) {
		if l.ShellSSH != nil {
			return *l.ShellSSH
		}
	}
	return false
}

// shellLayers are conn's own settings and those of its folders, nearest first.
func shellLayers(conn store.Connection, folders []store.Folder) []store.InheritableSettings {
	chain := ancestorChain(conn.FolderID, folders)
	layers := []store.InheritableSettings{conn.Overrides}
	for i := len(chain) - 1; i >= 0; i-- {
		layers = append(layers, chain[i].Settings)
	}
	return layers
}
