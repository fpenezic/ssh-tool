package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// FolderJumpOffer is a jump host that several connections of a folder have each
// on their own, and that the folder could give them instead. An import leaves
// it so: the jump host comes with the same file, so the folder cannot have it
// yet.
type FolderJumpOffer struct {
	FolderID   string `json:"folder_id"`
	FolderName string `json:"folder_name"`
	Jump       string `json:"jump"` // as text, first dialled first
	Count      int    `json:"count"`
	// Hosts are the names of these connections.
	Hosts []string `json:"hosts"`
	// Keep is how many others in the folder go without a jump host. They get
	// "none" of their own, so nothing changes for them.
	Keep int `json:"keep"`
	// Key stands for all of this: taking the offer is refused once it changed.
	Key string `json:"key"`

	ids, keepConns, keepFolders []string
	spec                        *store.JumpHostSpec
}

// ImportFolderJump finds the offer for a folder, nil for none.
func (a *App) ImportFolderJump(folderID string) (*FolderJumpOffer, error) {
	if folderID == "" || a.isCatalogFolder(folderID) {
		return nil, nil
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(folders, func(f store.Folder) bool { return f.ID == folderID })
	if at < 0 || resolver.EffectiveFolderSettings(folderID, folders).JumpHost != nil {
		return nil, nil // it has one, or says that there is none
	}
	// The hosts of an inventory take what the folder gives, and have no place
	// for a "none" of their own.
	if dyn, err := a.db.IsDynamicFolder(folderID); err != nil || dyn {
		return nil, err
	}
	// What a catalog has is not ours to change, at any depth.
	parent := map[string]*string{}
	for _, f := range folders {
		parent[f.ID] = f.ParentID
	}
	for _, f := range folders {
		if f.CatalogID == nil {
			continue
		}
		up := f.ParentID
		for i := 0; up != nil && i < 1000; i++ {
			if *up == folderID {
				return nil, nil
			}
			up = parent[*up]
		}
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		return nil, err
	}
	names, byWay := map[string]string{}, map[string][]string{}
	spec := map[string]*store.JumpHostSpec{}
	var plain []store.Connection
	for _, c := range conns {
		names[c.ID] = c.Name
		if c.FolderID == nil || *c.FolderID != folderID || c.Protocol == "local" {
			continue
		}
		j := c.Overrides.JumpHost
		if j == nil {
			plain = append(plain, c)
		} else if j.Kind == "chain" && j.Chain != nil {
			b, err := json.Marshal(j.Chain)
			if err != nil {
				return nil, err
			}
			byWay[string(b)], spec[string(b)] = append(byWay[string(b)], c.ID), j.Chain
		}
	}
	way := ""
	for k, ids := range byWay {
		if len(ids) > len(byWay[way]) || len(ids) == len(byWay[way]) && k < way {
			way = k
		}
	}
	if len(byWay[way]) < 2 {
		return nil, nil
	}
	o := &FolderJumpOffer{FolderID: folderID, FolderName: folders[at].Name, Count: len(byWay[way]), ids: byWay[way], spec: spec[way]}
	for _, id := range o.ids {
		o.Hosts = append(o.Hosts, names[id])
	}
	first := "" // the jump host dialled first ends its own chain (resolver)
	if o.spec.ConnectionID != nil {
		first = *o.spec.ConnectionID
	}
	for h := o.spec; h != nil; h = h.Via {
		name := h.Hostname
		if h.ConnectionID != nil {
			if n := names[*h.ConnectionID]; n != "" {
				name = n
			}
		}
		if o.Jump != "" {
			name = o.Jump + ", " + name
		}
		o.Jump = name
	}
	for _, c := range plain {
		if c.CatalogID != nil {
			return nil, nil
		}
		if c.ID != first {
			o.keepConns = append(o.keepConns, c.ID)
		}
	}
	for _, f := range folders {
		if f.ParentID != nil && *f.ParentID == folderID && f.Settings.JumpHost == nil {
			o.keepFolders = append(o.keepFolders, f.ID)
		}
	}
	o.Keep = len(o.keepConns) + len(o.keepFolders)
	b, err := json.Marshal([]any{way, o.ids, o.keepConns, o.keepFolders})
	if err != nil {
		return nil, err
	}
	o.Key = string(b)
	return o, nil
}

// ImportFolderJumpTake puts the jump host on the folder and takes it off the
// connections, which inherit it from then on.
func (a *App) ImportFolderJumpTake(folderID, key string) error {
	o, err := a.ImportFolderJump(folderID)
	if err != nil {
		return err
	}
	if o == nil || o.Key != key {
		return errors.New("the folder has changed since, look at its connections again")
	}
	folders, err := a.db.ListFolders()
	if err != nil {
		return err
	}
	set := func(tx *sql.Tx, id string, j *store.JumpHostOverride) error {
		at := slices.IndexFunc(folders, func(f store.Folder) bool { return f.ID == id })
		if at < 0 {
			return fmt.Errorf("folder %s: %w", id, store.ErrNotFound)
		}
		s := folders[at].Settings
		s.JumpHost = j
		return a.db.UpdateFolderSettingsTx(tx, id, s)
	}
	none := &store.JumpHostOverride{Kind: "none"}
	return a.db.WithTx(func(tx *sql.Tx) error {
		if err := set(tx, folderID, &store.JumpHostOverride{Kind: "chain", Chain: o.spec}); err != nil {
			return err
		}
		for _, id := range o.keepFolders {
			if err := set(tx, id, none); err != nil {
				return err
			}
		}
		for _, id := range o.keepConns {
			if err := a.db.PatchConnectionOverridesTx(tx, id, store.InheritableSettings{JumpHost: none}, nil); err != nil {
				return err
			}
		}
		for _, id := range o.ids {
			if err := a.db.PatchConnectionOverridesTx(tx, id, store.InheritableSettings{}, []string{"jump_host"}); err != nil {
				return err
			}
		}
		return nil
	})
}
