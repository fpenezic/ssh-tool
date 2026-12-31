// Package resolver computes the merged ResolvedSettings a connection ships
// with, by walking its folder ancestor chain root->leaf and finally applying
// the connection's own overrides.
package resolver

import (
	"strings"

	"ssh-tool/internal/store"
)

// ResolveConnection: load + compute. Returns the merged settings to hand off
// to the SSH layer.
func ResolveConnection(db *store.DB, connectionID string) (*store.ResolvedSettings, error) {
	conn, err := db.GetConnection(connectionID)
	if err != nil {
		return nil, err
	}
	folders, err := db.ListFolders()
	if err != nil {
		return nil, err
	}
	rs := ResolveWith(*conn, folders)
	if err := ExpandJumpRefs(&rs, conn.ID, folders, DBLookup(db)); err != nil {
		return nil, err
	}
	return &rs, nil
}

// ResolveWithRefs is ResolveWith plus the bastion-connection expansion, for
// connections that have no row of their own (dynamic hosts, quick connect)
// but inherit a jump chain that may reference saved connections.
func ResolveWithRefs(db *store.DB, conn store.Connection, folders []store.Folder) (store.ResolvedSettings, error) {
	rs := ResolveWith(conn, folders)
	err := ExpandJumpRefs(&rs, conn.ID, folders, DBLookup(db))
	return rs, err
}

// DBLookup reads referenced connections straight from the store.
func DBLookup(db *store.DB) ConnLookup {
	return func(id string) (*store.Connection, error) {
		if e, ok := db.CatalogRefError(id, "jump host"); ok {
			return nil, e
		}
		if strings.HasPrefix(id, DynRefPrefix) {
			return lookupDynamic(id)
		}
		c, err := db.GetConnection(id)
		if err != nil || c == nil {
			return nil, errDeletedRef(id)
		}
		return c, nil
	}
}

// ResolveWith is pure: same inputs -> same outputs. Used by tests exhaustively.
func ResolveWith(conn store.Connection, folders []store.Folder) store.ResolvedSettings {
	rs := finalize(EffectiveOverrides(conn, folders), conn.Hostname)
	// The publisher writes "" onto the copy of a bastion that sets nothing,
	// so that it takes nothing from its new folder either. On a catalog's
	// connection it does not tell a picked Direct from that.
	if own := conn.Overrides.NetworkProfileID; conn.CatalogID != nil && own != nil && *own == "" {
		rs.NetworkDirect = false
	}
	return rs
}

// EffectiveOverrides is what a connection inherits from its folders merged
// with its own overrides, before defaults are filled in: the overrides it
// would need to behave the same way outside those folders (a catalog
// connection kept as a local one).
func EffectiveOverrides(conn store.Connection, folders []store.Folder) store.InheritableSettings {
	var merged store.InheritableSettings
	for _, f := range ancestorChain(conn.FolderID, folders) {
		merged = mergeSettings(merged, f.Settings)
	}
	merged = mergeSettings(merged, conn.Overrides)
	if merged.ShellSSH != nil {
		// Its folders decide it together with Sensitive (see ShellSSH), which
		// one value next to the other no longer tells.
		reach, _ := ShellSSH(conn, folders)
		merged.ShellSSH = &reach
	}
	return merged
}

// ancestorChain walks from `start` up to root, then reverses so the returned
// slice is root-first.
func ancestorChain(start *string, folders []store.Folder) []store.Folder {
	idx := make(map[string]store.Folder, len(folders))
	for _, f := range folders {
		idx[f.ID] = f
	}
	var chain []store.Folder
	current := start
	for i := 0; i < 10_000 && current != nil; i++ {
		f, ok := idx[*current]
		if !ok {
			break
		}
		chain = append(chain, f)
		current = f.ParentID
	}
	// reverse
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// mergeSettings: child wins on scalars. Maps deep-merge. jump_host is atomic
// (whole replace per JumpHostOverride).
func mergeSettings(base, over store.InheritableSettings) store.InheritableSettings {
	out := store.InheritableSettings{
		Username:          firstNonNil(over.Username, base.Username),
		Port:              firstNonNilU16(over.Port, base.Port),
		AuthRef:           firstNonNil(over.AuthRef, base.AuthRef),
		OTPRef:            firstNonNil(over.OTPRef, base.OTPRef),
		JumpHost:          firstNonNilJH(over.JumpHost, base.JumpHost),
		ColorTag:          firstNonNil(over.ColorTag, base.ColorTag),
		BroadcastGroupID:  firstNonNil(over.BroadcastGroupID, base.BroadcastGroupID),
		KeepaliveInterval: firstNonNilU32(over.KeepaliveInterval, base.KeepaliveInterval),
		TerminalType:      firstNonNil(over.TerminalType, base.TerminalType),
		InitialCommand:    firstNonNil(over.InitialCommand, base.InitialCommand),
		InitialCommandLineDelayMs: firstNonNilU32(
			over.InitialCommandLineDelayMs, base.InitialCommandLineDelayMs),
		BecomeUser:         firstNonNil(over.BecomeUser, base.BecomeUser),
		BecomeMethod:       firstNonNil(over.BecomeMethod, base.BecomeMethod),
		BecomeAuthRef:      firstNonNil(over.BecomeAuthRef, base.BecomeAuthRef),
		AutoReconnect:      firstNonNilBool(over.AutoReconnect, base.AutoReconnect),
		Verbose:            firstNonNilBool(over.Verbose, base.Verbose),
		ProbeLiveness:      firstNonNilBool(over.ProbeLiveness, base.ProbeLiveness),
		VncEnabled:         firstNonNilBool(over.VncEnabled, base.VncEnabled),
		VncPort:            firstNonNilU16(over.VncPort, base.VncPort),
		VncUseTunnel:       firstNonNilBool(over.VncUseTunnel, base.VncUseTunnel),
		VncDefault:         firstNonNilBool(over.VncDefault, base.VncDefault),
		NetworkProfileID:   firstNonNil(over.NetworkProfileID, base.NetworkProfileID),
		TunnelOnly:         firstNonNilBool(over.TunnelOnly, base.TunnelOnly),
		TunnelAutostart:    firstNonNilBool(over.TunnelAutostart, base.TunnelAutostart),
		KafkaEnabled:       firstNonNilBool(over.KafkaEnabled, base.KafkaEnabled),
		KafkaInTree:        firstNonNilBool(over.KafkaInTree, base.KafkaInTree),
		KafkaBootstrap:     firstNonNil(over.KafkaBootstrap, base.KafkaBootstrap),
		KafkaUseTunnel:     firstNonNilBool(over.KafkaUseTunnel, base.KafkaUseTunnel),
		KafkaDefault:       firstNonNilBool(over.KafkaDefault, base.KafkaDefault),
		KafkaReadOnly:      firstNonNilBool(over.KafkaReadOnly, base.KafkaReadOnly),
		KafkaTLS:           firstNonNilBool(over.KafkaTLS, base.KafkaTLS),
		KafkaTLSSkipVerify: firstNonNilBool(over.KafkaTLSSkipVerify, base.KafkaTLSSkipVerify),
		KafkaSASL:          firstNonNil(over.KafkaSASL, base.KafkaSASL),
		KafkaCredentialRef: firstNonNil(over.KafkaCredentialRef, base.KafkaCredentialRef),
		DbEnabled:          firstNonNilBool(over.DbEnabled, base.DbEnabled),
		DbEngine:           firstNonNil(over.DbEngine, base.DbEngine),
		DbAddr:             firstNonNil(over.DbAddr, base.DbAddr),
		DbName:             firstNonNil(over.DbName, base.DbName),
		DbUseTunnel:        firstNonNilBool(over.DbUseTunnel, base.DbUseTunnel),
		DbDefault:          firstNonNilBool(over.DbDefault, base.DbDefault),
		DbReadOnly:         firstNonNilBool(over.DbReadOnly, base.DbReadOnly),
		DbQueryTimeout:     firstNonNilU32(over.DbQueryTimeout, base.DbQueryTimeout),
		DbTLS:              firstNonNil(over.DbTLS, base.DbTLS),
		DbCredentialRef:    firstNonNil(over.DbCredentialRef, base.DbCredentialRef),
		Sensitive:          firstNonNilBool(over.Sensitive, base.Sensitive),
		Disabled:           firstNonNilBool(over.Disabled, base.Disabled),
		ConfirmOpen:        firstNonNilBool(over.ConfirmOpen, base.ConfirmOpen),
		ShellSSH:           firstNonNilBool(over.ShellSSH, base.ShellSSH),
		LlmSudo:            firstNonNilBool(over.LlmSudo, base.LlmSudo),
		// A folder's databases, then the connection's own.
		DbTargets: mergeTargets(base.DbTargets, over.DbTargets),
		DbLabel:   over.DbLabel,
		// The default among them; a target since removed falls back to
		// the connection's own.
		DbDefaultTarget: over.DbDefaultTarget,
		SSHOptions:      mergeMap(base.SSHOptions, over.SSHOptions),
		EnvVars:         mergeMap(base.EnvVars, over.EnvVars),
	}
	return out
}

// mergeTargets lists the databases from above first, then the ones this
// level adds. An entry whose id is already listed adjusts that one (its
// non-nil fields win, a non-empty name renames it); an Override entry with
// nothing to adjust is dropped, so a database removed from the folder does
// not come back as a blank row (also when an app older than the flag saved
// the override without it).
func mergeTargets(base, over []store.DbTarget) []store.DbTarget {
	if len(over) == 0 {
		return base
	}
	out := make([]store.DbTarget, 0, len(base))
	idx := make(map[string]int, len(base))
	for _, t := range base {
		if t.Override {
			continue
		}
		idx[t.ID] = len(out)
		out = append(out, t)
	}
	for _, t := range over {
		i, ok := idx[t.ID]
		if !ok {
			// A blank entry is an override an older app saved without its
			// flag: nothing to adjust any more, and no database of its own.
			if t.Override || blankTarget(t) {
				continue
			}
			idx[t.ID] = len(out)
			out = append(out, t)
			continue
		}
		m := out[i]
		if t.Name != "" {
			m.Name = t.Name
		}
		m.Engine = firstNonNil(t.Engine, m.Engine)
		m.Addr = firstNonNil(t.Addr, m.Addr)
		m.Database = firstNonNil(t.Database, m.Database)
		m.CredentialRef = firstNonNil(t.CredentialRef, m.CredentialRef)
		m.ReadOnly = firstNonNilBool(t.ReadOnly, m.ReadOnly)
		m.TLS = firstNonNil(t.TLS, m.TLS)
		m.UseTunnel = firstNonNilBool(t.UseTunnel, m.UseTunnel)
		m.InTree = firstNonNilBool(t.InTree, m.InTree)
		out[i] = m
	}
	return out
}

// blankTarget names no database of its own: no name, database, engine or
// address.
func blankTarget(t store.DbTarget) bool {
	empty := func(p *string) bool { return p == nil || strings.TrimSpace(*p) == "" }
	return strings.TrimSpace(t.Name) == "" && empty(t.Database) && empty(t.Engine) && empty(t.Addr)
}

func mergeMap(base, over map[string]string) map[string]string {
	if base == nil && over == nil {
		return nil
	}
	out := make(map[string]string, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

func finalize(s store.InheritableSettings, hostname string) store.ResolvedSettings {
	var jh *store.JumpHostSpec
	if s.JumpHost != nil {
		switch s.JumpHost.Kind {
		case "none":
			jh = nil
		case "chain":
			jh = s.JumpHost.Chain
		}
	}
	port := uint16(22)
	if s.Port != nil {
		port = *s.Port
	}
	keepalive := uint32(0)
	if s.KeepaliveInterval != nil {
		keepalive = *s.KeepaliveInterval
	}
	term := "xterm-256color"
	if s.TerminalType != nil {
		term = *s.TerminalType
	}
	initialCmd := ""
	if s.InitialCommand != nil {
		initialCmd = *s.InitialCommand
	}
	// 0 is a meaningful value here (send the lines back to back), so unlike
	// port or keepalive there is no non-zero default to fall back to.
	var initialCmdDelay uint32
	if s.InitialCommandLineDelayMs != nil {
		initialCmdDelay = *s.InitialCommandLineDelayMs
	}
	becomeUser, becomeMethod := "", ""
	var becomeAuth *string
	if s.BecomeUser != nil && strings.TrimSpace(*s.BecomeUser) != "" {
		becomeUser = strings.TrimSpace(*s.BecomeUser)
		becomeMethod = "sudo"
		if s.BecomeMethod != nil && *s.BecomeMethod == "su" {
			becomeMethod = "su"
		}
		if s.BecomeAuthRef != nil && *s.BecomeAuthRef != "" {
			becomeAuth = s.BecomeAuthRef
		}
	}
	vncPort := uint16(5900)
	if s.VncPort != nil && *s.VncPort != 0 {
		vncPort = *s.VncPort
	}
	ssh := s.SSHOptions
	if ssh == nil {
		ssh = map[string]string{}
	}
	env := s.EnvVars
	if env == nil {
		env = map[string]string{}
	}
	// An explicit "" override means "direct" - normalize to nil so
	// consumers only branch on non-nil; NetworkDirect keeps that it was a
	// choice (ExpandJumpRefs).
	netProfile := s.NetworkProfileID
	netDirect := netProfile != nil && *netProfile == ""
	if netDirect {
		netProfile = nil
	}
	// Same for the credential: an explicit "" on a connection stops the
	// folder's credential from being inherited ("None" in the editor), so
	// the connection's own password or the connect-time prompt is used.
	authRef := s.AuthRef
	if authRef != nil && *authRef == "" {
		authRef = nil
	}
	otpRef := s.OTPRef
	if otpRef != nil && *otpRef == "" {
		otpRef = nil
	}
	kafkaBootstrap := ""
	if s.KafkaBootstrap != nil {
		kafkaBootstrap = strings.TrimSpace(*s.KafkaBootstrap)
	}
	kafkaSASL := ""
	if s.KafkaSASL != nil {
		kafkaSASL = *s.KafkaSASL
	}
	kafkaCred := s.KafkaCredentialRef
	if kafkaCred != nil && *kafkaCred == "" {
		kafkaCred = nil
	}
	dbCred := s.DbCredentialRef
	if dbCred != nil && *dbCred == "" {
		dbCred = nil
	}
	dbEngine := strOr(s.DbEngine, "postgres")
	dbTLS := strOr(s.DbTLS, "disable")
	return store.ResolvedSettings{
		// A pasted hostname can carry a newline or spaces; every dial and
		// probe goes through here, so older rows work too.
		Hostname:                  strings.TrimSpace(hostname),
		OTPRef:                    otpRef,
		Username:                  s.Username,
		Port:                      port,
		AuthRef:                   authRef,
		JumpHost:                  jh,
		SSHOptions:                ssh,
		EnvVars:                   env,
		ColorTag:                  s.ColorTag,
		BroadcastGroupID:          s.BroadcastGroupID,
		KeepaliveInterval:         keepalive,
		TerminalType:              term,
		InitialCommand:            initialCmd,
		InitialCommandLineDelayMs: initialCmdDelay,
		BecomeUser:                becomeUser,
		BecomeMethod:              becomeMethod,
		BecomeAuthRef:             becomeAuth,
		AutoReconnect:             s.AutoReconnect != nil && *s.AutoReconnect,
		Verbose:                   s.Verbose != nil && *s.Verbose,
		// Default true: probe unless a folder explicitly opted out. The global
		// switch gates whether probing runs at all; this only lets a folder
		// exclude itself.
		ProbeLiveness:      s.ProbeLiveness == nil || *s.ProbeLiveness,
		VncEnabled:         s.VncEnabled != nil && *s.VncEnabled,
		VncPort:            vncPort,
		VncUseTunnel:       s.VncUseTunnel != nil && *s.VncUseTunnel,
		VncDefault:         s.VncDefault != nil && *s.VncDefault,
		NetworkProfileID:   netProfile,
		NetworkDirect:      netDirect,
		TunnelOnly:         s.TunnelOnly != nil && *s.TunnelOnly,
		TunnelAutostart:    s.TunnelAutostart != nil && *s.TunnelAutostart,
		KafkaEnabled:       s.KafkaEnabled != nil && *s.KafkaEnabled,
		KafkaBootstrap:     kafkaBootstrap,
		KafkaUseTunnel:     s.KafkaUseTunnel == nil || *s.KafkaUseTunnel,
		KafkaDefault:       s.KafkaDefault != nil && *s.KafkaDefault,
		KafkaReadOnly:      s.KafkaReadOnly != nil && *s.KafkaReadOnly,
		KafkaTLS:           s.KafkaTLS != nil && *s.KafkaTLS,
		KafkaTLSSkipVerify: s.KafkaTLSSkipVerify != nil && *s.KafkaTLSSkipVerify,
		KafkaSASL:          kafkaSASL,
		KafkaCredentialRef: kafkaCred,
		DbEnabled:          s.DbEnabled != nil && *s.DbEnabled,
		DbEngine:           dbEngine,
		DbAddr:             strOr(s.DbAddr, ""),
		DbName:             strOr(s.DbName, ""),
		DbUseTunnel:        s.DbUseTunnel == nil || *s.DbUseTunnel,
		DbDefault:          s.DbDefault != nil && *s.DbDefault,
		DbReadOnly:         s.DbReadOnly != nil && *s.DbReadOnly,
		DbQueryTimeout:     u32Or(s.DbQueryTimeout, 0),
		DbTLS:              dbTLS,
		DbCredentialRef:    dbCred,
		DbTargets:          s.DbTargets,
		DbLabel:            strOr(s.DbLabel, ""),
		DbDefaultTarget:    dbDefaultTarget(s),
		Sensitive:          s.Sensitive != nil && *s.Sensitive,
		Disabled:           s.Disabled != nil && *s.Disabled,
		ConfirmOpen:        s.ConfirmOpen != nil && *s.ConfirmOpen,
		LlmSudo:            s.LlmSudo != nil && *s.LlmSudo,
	}
}

func firstNonNil(a, b *string) *string {
	if a != nil {
		return a
	}
	return b
}
func firstNonNilU16(a, b *uint16) *uint16 {
	if a != nil {
		return a
	}
	return b
}
func firstNonNilU32(a, b *uint32) *uint32 {
	if a != nil {
		return a
	}
	return b
}
func firstNonNilJH(a, b *store.JumpHostOverride) *store.JumpHostOverride {
	if a != nil {
		return a
	}
	return b
}
func firstNonNilBool(a, b *bool) *bool {
	if a != nil {
		return a
	}
	return b
}

// strOr is the trimmed value of an optional string, def when unset or
// blank.
func u32Or(p *uint32, def uint32) uint32 {
	if p == nil {
		return def
	}
	return *p
}

func strOr(p *string, def string) string {
	if p == nil {
		return def
	}
	if v := strings.TrimSpace(*p); v != "" {
		return v
	}
	return def
}

// dbDefaultTarget is the listed database marked default, "" for the
// connection's own (also when the marked one is no longer listed).
func dbDefaultTarget(s store.InheritableSettings) string {
	if s.DbDefaultTarget == nil || *s.DbDefaultTarget == "" {
		return ""
	}
	for _, t := range s.DbTargets {
		if t.ID == *s.DbDefaultTarget {
			return t.ID
		}
	}
	return ""
}

// MergeDbTargets is the database-target merge of folder inheritance (the
// lower level's entries are added, an entry with a known id adjusts it),
// for other layers that merge the same way (a catalog record's local
// layer).
func MergeDbTargets(base, over []store.DbTarget) []store.DbTarget { return mergeTargets(base, over) }

// EffectiveFolderSettings is what a folder inherits from its ancestors
// merged with its own settings: the settings it would need at the top of
// the tree to behave the same way (a catalog folder kept as a local one).
func EffectiveFolderSettings(folderID string, folders []store.Folder) store.InheritableSettings {
	var merged store.InheritableSettings
	id := folderID
	for _, f := range ancestorChain(&id, folders) {
		merged = mergeSettings(merged, f.Settings)
	}
	if merged.ShellSSH != nil { // as in EffectiveOverrides
		reach, _ := ShellSSH(store.Connection{FolderID: &id}, folders)
		merged.ShellSSH = &reach
	}
	// mergeSettings keeps the connection-only fields from the lower level
	// only; a folder carries none of them.
	return merged
}
