package carry

import (
	"fmt"
	"strings"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// Folder is what the folder an import goes into already gives its
// connections. A value written on a connection wins over the folder's for
// good, so one that says the same is left out: a later change on the folder
// then reaches the connection.
type Folder struct {
	set       store.InheritableSettings
	any       bool
	left, own Left
}

// NewFolder reads the folder, those above it included. "" is the root, which
// gives nothing.
func NewFolder(db *store.DB, id string) (*Folder, error) {
	f := &Folder{}
	if id == "" {
		return f, nil
	}
	folders, err := db.ListFolders()
	if err != nil {
		return nil, fmt.Errorf("list folders: %w", err)
	}
	f.any = true
	f.set = resolver.EffectiveOverrides(store.Connection{FolderID: &id}, folders)
	return f, nil
}

// Trim takes out of o what the folder gives anyway. jump names the
// connection's jump hosts for the lists; listed puts the connection on them,
// for once it is saved.
//
// Only the folder's own username counts, not one that comes with its
// credential: a key added to the connection later replaces the credential,
// and the username would go with it.
func (f *Folder) Trim(name string, o *store.InheritableSettings, jump string) (listed func()) {
	if !f.any {
		return func() {}
	}
	var left, own []string
	note := func(same bool, what string) bool {
		if same {
			left = append(left, what)
		} else {
			own = append(own, what)
		}
		return same
	}
	if o.Username != nil && note(f.set.Username != nil && *f.set.Username == *o.Username, "user "+*o.Username) {
		o.Username = nil
	}
	if o.Port != nil && note(f.set.Port != nil && *f.set.Port == *o.Port, fmt.Sprintf("port %d", *o.Port)) {
		o.Port = nil
	}
	if o.JumpHost != nil && note(sameJump(f.set.JumpHost, o.JumpHost), "jump host "+jump) {
		o.JumpHost = nil
	}
	if o.KeepaliveInterval != nil && note(f.set.KeepaliveInterval != nil && *f.set.KeepaliveInterval == *o.KeepaliveInterval, fmt.Sprintf("keepalive %d s", *o.KeepaliveInterval)) {
		o.KeepaliveInterval = nil
	}
	return func() {
		for _, w := range left {
			f.left.Add(w, name)
		}
		for _, w := range own {
			f.own.Add(w, name)
		}
	}
}

// Left lists what was left to the folder, Own what the connections got
// although it also could be the folder's, each with the connections.
func (f *Folder) Left() []NotCarried { return f.left.List() }
func (f *Folder) Own() []NotCarried  { return f.own.List() }

// HopNames is a way in as text, first dialled first.
func HopNames(hops []Hop) string {
	names := make([]string, len(hops))
	for i, h := range hops {
		names[i] = h.Host
		if h.Name != "" {
			names[i] = h.Name
		}
	}
	return strings.Join(names, ", ")
}

// sameJump: the folder's way in is the imported one. A login the folder sets
// for a hop does not make it another: an import carries none.
func sameJump(folder, own *store.JumpHostOverride) bool {
	if folder == nil || folder.Kind != "chain" || own == nil || own.Kind != "chain" {
		return false
	}
	a, b := folder.Chain, own.Chain
	for ; a != nil && b != nil; a, b = a.Via, b.Via {
		if (a.ConnectionID == nil) != (b.ConnectionID == nil) || text(a.Username) != text(b.Username) {
			return false
		}
		if a.ConnectionID != nil {
			if *a.ConnectionID != *b.ConnectionID || a.Port != nil {
				return false
			}
		} else if !strings.EqualFold(a.Hostname, b.Hostname) || hopPort(a) != hopPort(b) {
			return false
		}
	}
	return a == nil && b == nil
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func hopPort(j *store.JumpHostSpec) uint16 {
	if j.Port == nil || *j.Port == 0 {
		return 22
	}
	return *j.Port
}
