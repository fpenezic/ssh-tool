package main

import (
	"context"
	"errors"
	"log"
	"os/user"
	"strings"

	"ssh-tool/internal/importer/sshconfig"
	"ssh-tool/internal/inventory"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// applySSHConfigHost puts what the user's ssh config says about a host on its
// connection. A jump host that is in the folder too goes in by reference, so
// it signs in as it does when opened itself.
func (a *App) applySSHConfigHost(c *store.Connection, entry *store.DynamicEntry) {
	h := inventory.SSHConfigHostOf(entry.Raw)
	if h == nil {
		return
	}
	if h.User != "" {
		c.Overrides.Username = &h.User
	}
	if h.Port != 0 {
		c.Overrides.Port = &h.Port
	}
	c.Overrides.KeepaliveInterval = h.Keepalive
	if h.Direct {
		c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "none"}
	}
	var next *store.JumpHostSpec
	for i := len(h.Jumps) - 1; i >= 0; i-- {
		j := h.Jumps[i]
		spec := &store.JumpHostSpec{Hostname: j.Host, Via: next}
		if j.Alias != "" {
			ref := resolver.DynRef(entry.FolderID, j.Alias)
			spec.ConnectionID = &ref
		}
		if j.User != "" {
			spec.Username = &j.User
		} else if j.Alias == "" {
			spec.Username, _ = a.sshConfigUser(store.Connection{Name: j.Host, FolderID: &entry.FolderID})
		}
		if j.Port != 0 {
			spec.Port = &j.Port
		}
		next = spec
	}
	if next != nil {
		c.Overrides.JumpHost = &store.JumpHostOverride{Kind: "chain", Chain: next}
	}
}

// sshConfigHopUser gives a jump host from an ssh config a user when neither the
// config nor the app has one for it. Left out, the hop would sign in as the
// user of the host behind it; ssh takes the user of this machine.
func (a *App) sshConfigHopUser(c *store.Connection, entry *store.DynamicEntry) {
	if inventory.SSHConfigHostOf(entry.Raw) != nil && c.Overrides.Username == nil {
		c.Overrides.Username, _ = a.sshConfigUser(*c)
	}
}

// sshConfigSavedUser is for a host that becomes a connection of its own: as a
// jump host it is that connection from then on, and nobody fills in this
// machine's user any more. One its folders or credential set stays inherited.
func (a *App) sshConfigSavedUser(c *store.Connection, entry *store.DynamicEntry) {
	if inventory.SSHConfigHostOf(entry.Raw) == nil || c.Overrides.Username != nil {
		return
	}
	if name, machine := a.sshConfigUser(*c); machine {
		c.Overrides.Username = name
	}
}

// sshConfigUser is the user c signs in with: what its folders or its credential
// set, else this machine's (machine). nil when there is no telling.
func (a *App) sshConfigUser(c store.Connection) (name *string, machine bool) {
	folders, err := a.db.ListFolders()
	if err != nil {
		log.Printf("ssh config: %v", err)
		return nil, false
	}
	rs := resolver.ResolveWith(c, folders)
	if rs.Username != nil && *rs.Username != "" {
		return rs.Username, false
	}
	if rs.AuthRef != nil {
		cred, err := a.db.GetCredential(*rs.AuthRef)
		if err != nil {
			log.Printf("ssh config: the user of the credential for %s: %v", c.Name, err)
		} else if cred != nil && cred.DefaultUsername != nil && *cred.DefaultUsername != "" {
			return cred.DefaultUsername, false
		}
	}
	u, err := user.Current()
	if err != nil {
		log.Printf("ssh config: the user of this machine: %v", err)
		return nil, false
	}
	me := u.Username[strings.LastIndex(u.Username, `\`)+1:] // DOMAIN\name
	if me == "" {
		return nil, false
	}
	return &me, true
}

// sshConfigFolder is the configuration of a folder that follows an ssh config.
func (a *App) sshConfigFolder(folderID string) (map[string]any, error) {
	df, err := a.db.GetDynamicFolder(folderID)
	if err != nil {
		return nil, err
	}
	if df == nil || df.Provider != (inventory.SSHConfig{}).Name() {
		return nil, errors.New("this folder does not follow an ssh config")
	}
	return df.Config, nil
}

// SSHConfigPlace is where a host is written.
type SSHConfigPlace struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

// SSHConfigHostPlace says where in the files the host stands now.
func (a *App) SSHConfigHostPlace(folderID, name string) (*SSHConfigPlace, error) {
	cfg, err := a.sshConfigFolder(folderID)
	if err != nil {
		return nil, err
	}
	path, line, err := inventory.SSHConfigPlaceOf(cfg, name)
	if err != nil {
		return nil, err
	}
	return &SSHConfigPlace{Path: path, Line: line}, nil
}

// SSHConfigHostOpen opens that place in the user's text editor. It looks again:
// the file may have changed since it was shown.
func (a *App) SSHConfigHostOpen(folderID, name string) error {
	p, err := a.SSHConfigHostPlace(folderID, name)
	if err != nil {
		return err
	}
	return openAtLine(p.Path, p.Line)
}

// SSHConfigHostGet is a host the app added, as its form shows it: what is
// written for it, not what the config adds from elsewhere.
func (a *App) SSHConfigHostGet(folderID, name string) (*sshconfig.HostLines, error) {
	cfg, err := a.sshConfigFolder(folderID)
	if err != nil {
		return nil, err
	}
	return inventory.ReadSSHConfigHost(cfg, name)
}

// SSHConfigHostSave adds a host to the ssh config the folder follows, or
// changes one the app added (was: as its form showed it). When the answer says NeedsInclude nothing was
// written: ask, then call again with its Config as includeIn.
func (a *App) SSHConfigHostSave(folderID string, host sshconfig.HostLines, was *sshconfig.HostLines, includeIn string) (*inventory.SSHConfigWrite, error) {
	cfg, err := a.sshConfigFolder(folderID)
	if err != nil {
		return nil, err
	}
	others, err := a.sshConfigConfigs()
	if err != nil {
		return nil, err
	}
	out, err := inventory.SaveSSHConfigHost(cfg, host, was, includeIn, others)
	if err != nil || out.NeedsInclude {
		return out, err
	}
	name := strings.TrimSpace(host.Name)
	a.recordAudit("ssh_config_host_save", name, map[string]string{"folder_id": folderID})
	a.sshConfigChanged(folderID)
	entries, err := a.db.ListDynamicEntries(folderID)
	if err != nil {
		log.Printf("ssh config: %v", err) // the host is written
		return out, nil
	}
	for _, e := range entries {
		if e.ExternalID == name {
			out.EntryID = e.ID
		}
	}
	return out, nil
}

// sshConfigConfigs are the configurations of all folders on an ssh config.
func (a *App) sshConfigConfigs() ([]map[string]any, error) {
	folders, err := a.db.ListDynamicFolders()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, f := range folders {
		if f.Provider == (inventory.SSHConfig{}).Name() {
			out = append(out, f.Config)
		}
	}
	return out, nil
}

// SSHConfigHostUsers lists the hosts that go through a host the app added, in
// any followed config.
func (a *App) SSHConfigHostUsers(name string) (*inventory.SSHConfigUsers, error) {
	cfgs, err := a.sshConfigConfigs()
	if err != nil {
		return nil, err
	}
	users := inventory.SSHConfigJumpUsers(cfgs, name)
	return &users, nil
}

// SSHConfigHostRemove takes a host the app added out of the ssh config.
func (a *App) SSHConfigHostRemove(folderID, name string) error {
	cfg, err := a.sshConfigFolder(folderID)
	if err != nil {
		return err
	}
	if err := inventory.RemoveSSHConfigHost(cfg, name); err != nil {
		return err
	}
	a.recordAudit("ssh_config_host_remove", name, map[string]string{"folder_id": folderID})
	a.sshConfigChanged(folderID)
	return nil
}

// sshConfigChanged reads the folder again, and the others that may follow the
// same file. A failure shows on the folder.
func (a *App) sshConfigChanged(folderID string) {
	if err := a.inventory.Refresh(context.Background(), folderID, true); err != nil {
		log.Printf("ssh config: read %s again: %v", folderID, err)
	}
	a.inventory.ReloadLocalFiles()
}
