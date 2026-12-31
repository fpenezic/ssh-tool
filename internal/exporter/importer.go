package exporter

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"ssh-tool/internal/importer/carry"
	"ssh-tool/internal/resolver"
	"ssh-tool/internal/store"
)

// ConflictMode controls how the importer reacts to an existing row.
type ConflictMode string

const (
	// ConflictSkip leaves the existing row in place and reports the
	// archived one in the summary's Skipped slice.
	ConflictSkip ConflictMode = "skip"
	// ConflictRename appends " (imported)" to the new row's name and
	// inserts it alongside the existing one. Useful for migrating from
	// a sibling laptop without losing either side.
	ConflictRename ConflictMode = "rename"
	// ConflictOverwrite replaces the existing row by id. Most invasive;
	// keep it opt-in.
	ConflictOverwrite ConflictMode = "overwrite"
)

// ImportOptions tunes apply behaviour.
type ImportOptions struct {
	Conflict ConflictMode
	// DryRun = true reports what would happen without touching the DB.
	DryRun bool
	// SecretPassphrase is required to unwrap credential secrets if the
	// archive includes them.
	SecretPassphrase string
	// TargetFolderID, when non-empty, places every root folder and
	// every root-level connection from the archive underneath this
	// existing folder. Nested folders / connections inside the
	// archive keep their relative structure. Empty = import at root
	// (legacy behaviour).
	TargetFolderID string
	// LinkExistingCredentials lets archive credential references resolve
	// to credentials that already exist in this store by the same id
	// (re-importing your own export). Off by default: an archive is
	// untrusted input, and an id it names must not be enough to point an
	// imported host at a secret that was here before the import. With it
	// off such references are dropped to "inherit" and listed in
	// CredsNotLinked so the preview can offer the option.
	LinkExistingCredentials bool
}

// ImportSummary lists what the apply did (or would do, in dry-run).
type ImportSummary struct {
	FoldersCreated     []string `json:"folders_created"`
	FoldersUpdated     []string `json:"folders_updated"`
	FoldersSkipped     []string `json:"folders_skipped"`
	ConnsCreated       []string `json:"conns_created"`
	ConnsUpdated       []string `json:"conns_updated"`
	ConnsSkipped       []string `json:"conns_skipped"`
	CredsCreated       []string `json:"creds_created"`
	CredsSkipped       []string `json:"creds_skipped"`
	CredFoldersCreated []string `json:"cred_folders_created,omitempty"`
	CredFoldersSkipped []string `json:"cred_folders_skipped,omitempty"`
	// CredsLinked: local credentials (by name) that imported connections,
	// folders or dynamic folders now use (LinkExistingCredentials on).
	// CredsNotLinked: local credentials an archive reference named but
	// that were not linked because the option is off.
	CredsLinked    []string `json:"creds_linked,omitempty"`
	CredsNotLinked []string `json:"creds_not_linked,omitempty"`
	// HostChanges lists "name: old -> new" for connections an overwrite
	// import points at a different hostname. Such a row keeps its saved
	// per-connection password unless the archive restores one, so the
	// preview has to show it.
	HostChanges []string `json:"host_changes,omitempty"`
	// TargetInheritsCreds: the chosen Import-into folder (or a folder above
	// it) sets a credential, so imported rows without their own inherit
	// it. The target is the user's choice, so this is reported, not
	// refused.
	TargetInheritsCreds bool `json:"target_inherits_creds,omitempty"`
	// JumpHostsLinked / JumpHostsNotLinked: hosts of yours (by name) that
	// an imported jump chain goes through, which then authenticate with
	// their saved credentials. Linked only with LinkExistingCredentials;
	// otherwise the hop is cleared.
	JumpHostsLinked    []string `json:"jump_hosts_linked,omitempty"`
	JumpHostsNotLinked []string `json:"jump_hosts_not_linked,omitempty"`
	SecretsImported    int      `json:"secrets_imported"`
	// ImagesImported counts custom icon blobs landed (or matched to
	// an existing content-addressed row).
	ImagesImported int `json:"images_imported"`
	// ConnPasswordsImported counts restored per-connection password
	// overrides (password stored on the connection row itself, no
	// credential entry involved).
	ConnPasswordsImported int      `json:"conn_passwords_imported"`
	ForwardsCreated       int      `json:"forwards_created"`
	Warnings              []string `json:"warnings"`
}

// Decode parses an archive from raw bytes. Format auto-detect: any input
// whose first non-comment, non-whitespace character is `{` is JSON,
// otherwise TOML. The catalog's bundle endpoint can prepend header
// comments (`# catalog-bundle generated at ...`) so we skip past those
// before deciding.
func Decode(text string) (*Archive, error) {
	t := skipLeadingComments(text)
	var arc Archive
	if strings.HasPrefix(t, "{") {
		// JSON parser doesn't tolerate the prepended # lines, so feed
		// it the comment-stripped tail. TOML does tolerate them so
		// the original `text` is fine in the else branch.
		if err := json.Unmarshal([]byte(t), &arc); err != nil {
			return nil, fmt.Errorf("parse json: %w", err)
		}
	} else {
		if err := toml.Unmarshal([]byte(text), &arc); err != nil {
			return nil, fmt.Errorf("parse toml: %w", err)
		}
	}
	if arc.SchemaVersion == 0 {
		return nil, fmt.Errorf("missing schema_version")
	}
	if arc.SchemaVersion > currentSchemaVersion {
		return nil, fmt.Errorf("archive schema %d is newer than supported %d",
			arc.SchemaVersion, currentSchemaVersion)
	}
	return &arc, nil
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

// skipLeadingComments walks past any number of leading lines that
// start with `#` (after whitespace), plus the whitespace itself.
// Used so the JSON branch of Decode tolerates the catalog's
// `# catalog-bundle ...` headers.
func skipLeadingComments(text string) string {
	for {
		text = strings.TrimLeftFunc(text, isSpace)
		if !strings.HasPrefix(text, "#") {
			return text
		}
		// Drop the comment line.
		nl := strings.IndexByte(text, '\n')
		if nl < 0 {
			return ""
		}
		text = text[nl+1:]
	}
}

// SecretWriter stores a freshly imported secret payload under the given
// vault key, returning the key actually used (caller may rewrite it).
type SecretWriter func(credID string, plain []byte) (vaultKey string, err error)

// Apply walks the archive and writes its contents through db. With
// DryRun set, no writes happen - the summary still reflects what the
// run would do.
func Apply(
	db *store.DB,
	arc *Archive,
	opts ImportOptions,
	storeSecret SecretWriter,
) (*ImportSummary, error) {
	sum := &ImportSummary{}

	// Snapshot existing rows so we can detect conflicts by id without
	// round-tripping the DB inside hot loops.
	existingFolders, _ := db.ListFolders()
	existingConns, _ := db.ListConnections(nil)
	existingCreds, _ := db.ListCredentials()
	folderByID := map[string]*store.Folder{}
	connByID := map[string]*store.Connection{}
	credByID := map[string]*store.CredentialRef{}
	// Catalog rows and the credentials made for catalog references are
	// not the import's to overwrite or link: they are left out, so an
	// archive record with such an id is imported as a new local one.
	for i := range existingFolders {
		if existingFolders[i].CatalogID == nil {
			folderByID[existingFolders[i].ID] = &existingFolders[i]
		}
	}
	for i := range existingConns {
		if existingConns[i].CatalogID == nil {
			connByID[existingConns[i].ID] = &existingConns[i]
		}
	}
	for i := range existingCreds {
		if !store.IsCatalogCredential(existingCreds[i].ID) {
			credByID[existingCreds[i].ID] = &existingCreds[i]
		}
	}

	// CreateFolder / CreateConnection / CreateCredential each mint a
	// fresh uuid, so the import has to maintain a OLD -> NEW id map
	// for every entity. Connections + jump chains + folder settings
	// reference auth_ref by id; folders themselves reference parent
	// folders by id. Without remapping, every child gets the archive's
	// original id which doesn't exist in this DB (FK constraint fails).
	folderIDMap := map[string]string{}
	// folderWritten: archive folder ids whose row this import created or
	// overwrote - the ones whose jump-chain connection references get
	// remapped once the connection ids are known.
	folderWritten := map[string]bool{}
	// skippedLocalFolder: archive folder ids skip mode mapped onto an
	// existing local folder (its dynamic hosts keep local credentials).
	skippedLocalFolder := map[string]bool{}
	folderReusedLocal := func(id string) bool { return skippedLocalFolder[id] }
	credIDMap := map[string]string{}

	// resolveAuthRef maps an archive credential id to its final local id.
	// Resolvable when the credential is minted by this import (credIDMap,
	// filled by the credentials pass below), or - only with
	// LinkExistingCredentials - when it already exists locally by that id
	// (re-importing onto the same machine). Anything else is dropped to
	// "inherit" by the remap helpers; a local id refused here is listed in
	// CredsNotLinked.
	linked, notLinked := map[string]bool{}, map[string]bool{}
	linkExisting := func(id string) bool {
		c, ok := credByID[id]
		if !ok {
			return false
		}
		if opts.LinkExistingCredentials {
			if !linked[id] {
				linked[id] = true
				sum.CredsLinked = append(sum.CredsLinked, c.Name)
			}
			return true
		}
		if !notLinked[id] {
			notLinked[id] = true
			sum.CredsNotLinked = append(sum.CredsNotLinked, c.Name)
		}
		return false
	}
	resolveAuthRef := func(id string) (string, bool) {
		if newID, ok := credIDMap[id]; ok {
			return newID, true
		}
		if linkExisting(id) {
			return id, true
		}
		return "", false
	}
	// Record every reference to an existing local credential up front, so
	// a dry run (which skips the writing passes) still lists them in
	// CredsLinked / CredsNotLinked. An archive credential whose id exists
	// locally is never minted, so any such reference is a link.
	probe := func(id string) (string, bool) {
		if _, ok := credByID[id]; ok {
			linkExisting(id)
		}
		return id, true
	}
	if opts.TargetFolderID != "" && folderHandsDownCreds(opts.TargetFolderID, folderByID) {
		sum.TargetInheritsCreds = true
		name := opts.TargetFolderID
		if f, ok := folderByID[opts.TargetFolderID]; ok {
			name = f.Name
		}
		sum.Warnings = append(sum.Warnings,
			fmt.Sprintf("imported connections without their own credential inherit the one set on %s (or a folder above it) - and connect to the hosts the archive names", name))
	}
	written := func(exists bool) bool {
		return !exists || (opts.Conflict != ConflictSkip && opts.Conflict != "")
	}
	for _, f := range arc.Folders {
		if _, exists := folderByID[f.ID]; !written(exists) {
			continue
		}
		remapAuthRefInSettings(f.Settings, probe)
		if f.Dynamic != nil {
			for _, key := range dynCredConfigKeys {
				if id, _ := f.Dynamic.Config[key].(string); id != "" {
					probe(id)
				}
			}
		}
	}
	for _, c := range arc.Connections {
		if _, exists := connByID[c.ID]; !written(exists) {
			continue
		}
		remapAuthRefInSettings(c.Overrides, probe)
	}
	// Jump chains that go through one of the user's own hosts (a local
	// connection or dynamic folder the import does not create).
	archiveConn := map[string]bool{}
	for _, c := range arc.Connections {
		archiveConn[c.ID] = true
	}
	archiveFolder := map[string]bool{}
	for _, f := range arc.Folders {
		archiveFolder[f.ID] = true
	}
	skipMode := opts.Conflict == ConflictSkip || opts.Conflict == ""
	jumpSeen := map[string]bool{}
	probeJump := func(j *store.JumpHostOverride) {
		if j == nil {
			return
		}
		for cur := j.Chain; cur != nil; cur = cur.Via {
			if cur.ConnectionID == nil || *cur.ConnectionID == "" {
				continue
			}
			id := *cur.ConnectionID
			name := ""
			if fid, _, ok := resolver.ParseDynRef(id); ok {
				if lf, here := folderByID[fid]; here && (!archiveFolder[fid] || skipMode) {
					name = lf.Name + " (inventory host)"
				}
			} else if lc, here := connByID[id]; here && (!archiveConn[id] || skipMode) {
				name = lc.Name
			}
			if name == "" || jumpSeen[id] {
				continue
			}
			jumpSeen[id] = true
			if opts.LinkExistingCredentials {
				sum.JumpHostsLinked = append(sum.JumpHostsLinked, name)
			} else {
				sum.JumpHostsNotLinked = append(sum.JumpHostsNotLinked, name)
			}
		}
	}
	for _, f := range arc.Folders {
		if _, exists := folderByID[f.ID]; written(exists) {
			probeJump(f.Settings.JumpHost)
		}
	}
	for _, c := range arc.Connections {
		if _, exists := connByID[c.ID]; written(exists) {
			probeJump(c.Overrides.JumpHost)
		}
	}
	if n := len(sum.JumpHostsNotLinked); n > 0 {
		sum.Warnings = append(sum.Warnings,
			fmt.Sprintf("%d jump host(s) of yours are not used (%s): the archive's hops through them are cleared; turn on \"Link to existing credentials\" only for an archive you trust", n, strings.Join(sum.JumpHostsNotLinked, ", ")))
	}
	// Collect dropped (dangling) auth_refs into one deduped warning so the
	// user sees that some connections fell back to inheriting a credential.
	droppedAuthRefs := map[string]bool{}
	noteDropped := func(ids []string) {
		for _, id := range ids {
			if _, local := credByID[id]; local {
				continue // a refused link, reported via CredsNotLinked
			}
			droppedAuthRefs[id] = true
		}
	}

	// ----- Icon images -----
	// Inserted first so folder / connection / credential passes can
	// link remapped icon ids as they create rows. PutImage is
	// content-addressed (md5): re-imports and logos shared across
	// archives resolve to the existing row instead of duplicating.
	imageIDMap := map[string]string{}
	for _, img := range arc.Images {
		data, err := base64.StdEncoding.DecodeString(img.B64)
		if err != nil || len(data) == 0 {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("image %s: bad base64, icon dropped", img.ID))
			continue
		}
		sum.ImagesImported++
		if opts.DryRun {
			imageIDMap[img.ID] = img.ID // synthetic for counting
			continue
		}
		newID, err := db.PutImage(data, img.MIME)
		if err != nil {
			sum.ImagesImported--
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("image %s: store: %v", img.ID, err))
			continue
		}
		imageIDMap[img.ID] = newID
	}
	// setIcon links a remapped icon onto a freshly written row;
	// shared by the three entity passes below.
	setIcon := func(oldIconID *string, link func(imageID string) error, what, name string) {
		if opts.DryRun || oldIconID == nil {
			return
		}
		newImgID, ok := imageIDMap[*oldIconID]
		if !ok {
			return // image missing from archive (or failed) - default icon
		}
		if err := link(newImgID); err != nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("%s %s: icon link: %v", what, name, err))
		}
	}

	// setNamedIcon restores a built-in (lucide) icon + colour. Mutually
	// exclusive with an uploaded image, so it's only applied when the
	// archive carried a name and no image link succeeded above; the store
	// setters clear icon_image_id anyway. No-op on dry-run / no name.
	setNamedIcon := func(iconName, iconColor *string, link func(name, color string) error, what, name string) {
		if opts.DryRun || iconName == nil || *iconName == "" {
			return
		}
		color := ""
		if iconColor != nil {
			color = *iconColor
		}
		if err := link(*iconName, color); err != nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("%s %s: named icon: %v", what, name, err))
		}
	}

	// ----- Credential folders first -----
	// The credential tree has its own folder hierarchy. Rebuild it
	// before the credentials so their FolderID can be remapped instead
	// of dropped (pre-section archives have none and import flat).
	// Reuse an existing folder when the id matches (re-import into the
	// same DB) or when name + remapped parent match (import on another
	// machine, repeated imports) - otherwise create.
	credFolderIDMap := map[string]string{}
	{
		existingCF, _ := db.ListCredentialFolders()
		cfByID := map[string]bool{}
		type cfKey struct{ parent, name string }
		cfByParentName := map[cfKey]string{}
		for _, f := range existingCF {
			cfByID[f.ID] = true
			p := ""
			if f.ParentID != nil {
				p = *f.ParentID
			}
			cfByParentName[cfKey{p, f.Name}] = f.ID
		}
		for _, f := range topoSortCredFolders(arc.CredentialFolders) {
			if cfByID[f.ID] {
				credFolderIDMap[f.ID] = f.ID
				sum.CredFoldersSkipped = append(sum.CredFoldersSkipped, f.Name)
				continue
			}
			newParent := ""
			var newParentPtr *string
			if f.ParentID != nil {
				if mapped, ok := credFolderIDMap[*f.ParentID]; ok {
					newParent = mapped
					newParentPtr = &mapped
				} else {
					sum.Warnings = append(sum.Warnings,
						fmt.Sprintf("credential folder %s: parent missing from archive, placing at root", f.Name))
				}
			}
			if id, ok := cfByParentName[cfKey{newParent, f.Name}]; ok {
				credFolderIDMap[f.ID] = id
				sum.CredFoldersSkipped = append(sum.CredFoldersSkipped, f.Name)
				continue
			}
			sum.CredFoldersCreated = append(sum.CredFoldersCreated, f.Name)
			if opts.DryRun {
				credFolderIDMap[f.ID] = f.ID // synthetic so children remap cleanly
				continue
			}
			created, err := db.CreateCredentialFolder(f.Name, newParentPtr)
			if err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("credential folder %s create: %v", f.Name, err))
				continue
			}
			credFolderIDMap[f.ID] = created.ID
			cfByParentName[cfKey{newParent, f.Name}] = created.ID
			setNamedIcon(f.IconName, f.IconColor, func(n, c string) error {
				return db.SetCredentialFolderNamedIcon(created.ID, n, c)
			}, "credential folder", f.Name)
			setIcon(f.IconImageID, func(imgID string) error {
				return db.SetCredentialFolderIcon(created.ID, imgID)
			}, "credential folder", f.Name)
		}
	}

	// ----- Credentials -----
	// Credentials need to land before connections so the auth_ref
	// remap has values when we walk connections. (The archive carries
	// only credentials that connections / folders actually reference,
	// so we'll have what we need.)
	for _, c := range arc.Credentials {
		if _, exists := credByID[c.ID]; exists {
			sum.CredsSkipped = append(sum.CredsSkipped, c.Name)
			// Not mapped here: a reference to it resolves through
			// resolveAuthRef / linkExisting, which links the existing
			// credential only when the user opted in.
			continue
		}
		sum.CredsCreated = append(sum.CredsCreated, c.Name)
		if p, _ := c.Config["key_path"].(string); p != "" {
			home, _ := os.UserHomeDir()
			if err := carry.OnShare(p, home); err != nil {
				cfg := maps.Clone(c.Config)
				delete(cfg, "key_path")
				c.Config = cfg
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("cred %s: the key file %v - cleared, set it in the credential", c.Name, err))
			}
		}
		if opts.DryRun {
			// Pretend the id stays so dry-run reporting (auth_ref
			// resolution) doesn't claim everything is unresolved.
			credIDMap[c.ID] = c.ID
			continue
		}
		// Credentials reference credential_folders, NOT connection
		// folders. Remap through the credential-folder pass above;
		// unmapped (pre-section archive, missing parent) lands at
		// root rather than risking an FK fail.
		var credFolderID *string
		if c.FolderID != nil {
			if mapped, ok := credFolderIDMap[*c.FolderID]; ok {
				credFolderID = &mapped
			}
		}
		newCred, err := db.CreateCredential(store.NewCredential{
			Name:            c.Name,
			Kind:            c.Kind,
			StorageMode:     c.StorageMode,
			FolderID:        credFolderID,
			Hint:            c.Hint,
			Tags:            c.Tags,
			Config:          c.Config,
			PublicKey:       c.PublicKey,
			DefaultUsername: c.DefaultUsername,
		})
		if err != nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("cred %s create: %v", c.Name, err))
			continue
		}
		credIDMap[c.ID] = newCred.ID
		setIcon(c.IconImageID, func(imgID string) error {
			return db.SetCredentialIcon(newCred.ID, imgID)
		}, "cred", c.Name)
		setNamedIcon(c.IconName, c.IconColor, func(n, col string) error {
			return db.SetCredentialNamedIcon(newCred.ID, n, col)
		}, "cred", c.Name)
		// Unwrap + restore secret if archive carries one.
		if arc.EncryptedSecrets != nil {
			if _, present := arc.EncryptedSecrets.CipherBy[c.ID]; !present {
				continue
			}
			if opts.SecretPassphrase == "" {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("cred %s: encrypted secret skipped (no passphrase)", c.Name))
				continue
			}
			plain, err := DecryptSecret(opts.SecretPassphrase, arc.EncryptedSecrets, c.ID)
			if err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("cred %s: decrypt: %v", c.Name, err))
				continue
			}
			vaultKey, err := storeSecret(newCred.ID, plain)
			if err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("cred %s: vault write: %v", c.Name, err))
				continue
			}
			if err := db.SetCredentialVaultKey(newCred.ID, vaultKey); err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("cred %s: vault_key link: %v", c.Name, err))
				continue
			}
			sum.SecretsImported++
		}
	}

	// ----- Folders, topologically sorted -----
	// Sort so a folder's parent is processed first; a child's ParentID
	// can then be remapped to the parent's freshly-minted id.
	sortedFolders, err := topoSortFolders(arc.Folders)
	if err != nil {
		// Cycle detected - give up rather than partial-write. Caller
		// gets a clear error rather than confusing FK failures.
		return nil, err
	}
	for _, f := range sortedFolders {
		if existing, exists := folderByID[f.ID]; exists {
			switch opts.Conflict {
			case ConflictSkip, "":
				// Reusing the local folder places the archive's new rows
				// under it, where they inherit its credentials. Without
				// the link opt-in that is the same binding resolveAuthRef
				// refuses, so such a folder is imported as a new one.
				if !opts.LinkExistingCredentials && folderHandsDownCreds(existing.ID, folderByID) {
					sum.Warnings = append(sum.Warnings,
						fmt.Sprintf("folder %s exists here and passes credentials down; imported as a new folder (turn on \"Link to existing credentials\" to merge into it)", existing.Name))
					f.Name = f.Name + " (imported)"
					break
				}
				sum.FoldersSkipped = append(sum.FoldersSkipped, f.Name)
				folderIDMap[f.ID] = existing.ID
				skippedLocalFolder[f.ID] = true
				continue
			case ConflictOverwrite:
				// Overwriting keeps the folder where it is, so whatever
				// the archive adds beneath it inherits the local chain's
				// credentials; same rule as skip.
				// Its settings (ports, jump hosts) also reach every saved
				// connection below it, so a subtree holding credentials
				// is left alone too.
				if !opts.LinkExistingCredentials && (folderHandsDownCreds(existing.ID, folderByID) ||
					folderSubtreeHasCreds(existing.ID, existingFolders, existingConns)) {
					sum.Warnings = append(sum.Warnings,
						fmt.Sprintf("folder %s holds or passes down credentials here; imported as a new folder instead of overwriting it (turn on \"Link to existing credentials\" to overwrite)", existing.Name))
					f.Name = f.Name + " (imported)"
					break
				}
				sum.FoldersUpdated = append(sum.FoldersUpdated, f.Name)
				folderIDMap[f.ID] = existing.ID
				folderWritten[f.ID] = true
				if opts.DryRun && f.Dynamic != nil { // for its warnings
					remapDynCredRefs(f.Dynamic.Config, resolveAuthRef, sum, f.Name)
				}
				if !opts.DryRun {
					settings, dropped := remapAuthRefInSettings(f.Settings, resolveAuthRef)
					settings.LlmSudo = existing.Settings.LlmSudo
					noteDropped(dropped)
					if _, err := db.UpdateFolder(store.UpdateFolder{
						ID:       existing.ID,
						Name:     &f.Name,
						Settings: &settings,
					}); err != nil {
						sum.Warnings = append(sum.Warnings,
							fmt.Sprintf("folder %s overwrite: %v", f.Name, err))
					}
					setIcon(f.IconImageID, func(imgID string) error {
						return db.SetFolderIcon(existing.ID, imgID)
					}, "folder", f.Name)
					setNamedIcon(f.IconName, f.IconColor, func(n, col string) error {
						return db.SetFolderNamedIcon(existing.ID, n, col)
					}, "folder", f.Name)
					if f.Dynamic != nil {
						df := store.DynamicFolder{
							FolderID:       existing.ID,
							Provider:       f.Dynamic.Provider,
							Config:         remapDynCredRefs(f.Dynamic.Config, resolveAuthRef, sum, f.Name),
							RefreshSeconds: f.Dynamic.RefreshSeconds,
						}
						var derr error
						if cur, _ := db.GetDynamicFolder(existing.ID); cur != nil {
							derr = db.UpdateDynamicFolder(df)
						} else {
							derr = db.CreateDynamicFolder(df)
						}
						if derr != nil {
							sum.Warnings = append(sum.Warnings,
								fmt.Sprintf("folder %s: dynamic config: %v", f.Name, derr))
						}
					}
				}
				continue
			case ConflictRename:
				f.Name = f.Name + " (imported)"
			}
		}
		sum.FoldersCreated = append(sum.FoldersCreated, f.Name)
		// Remap ParentID through the map built up so far. A nil
		// parent (root folder) stays nil; an old parent id that
		// hasn't been mapped (parent is missing from the archive)
		// also becomes nil with a warning so the import doesn't FK-fail.
		newParentID := remapFolderID(f.ParentID, folderIDMap)
		if f.ParentID != nil && newParentID == nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("folder %s: parent %s missing from archive, placing at root",
					f.Name, *f.ParentID))
		}
		if newParentID == nil && opts.TargetFolderID != "" {
			t := opts.TargetFolderID
			newParentID = &t
		}
		settings, droppedF := remapAuthRefInSettings(f.Settings, resolveAuthRef)
		noteDropped(droppedF)
		if opts.DryRun {
			if f.Dynamic != nil { // for its warnings
				remapDynCredRefs(f.Dynamic.Config, resolveAuthRef, sum, f.Name)
			}
			folderIDMap[f.ID] = f.ID // synthetic so children remap cleanly
			continue
		}
		created, err := db.CreateFolder(store.NewFolder{
			ParentID: newParentID,
			Name:     f.Name,
			Settings: settings,
		})
		if err != nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("folder %s create: %v", f.Name, err))
			continue
		}
		folderIDMap[f.ID] = created.ID
		folderWritten[f.ID] = true
		setIcon(f.IconImageID, func(imgID string) error {
			return db.SetFolderIcon(created.ID, imgID)
		}, "folder", f.Name)
		setNamedIcon(f.IconName, f.IconColor, func(n, col string) error {
			return db.SetFolderNamedIcon(created.ID, n, col)
		}, "folder", f.Name)
		// Dynamic-inventory side table. Cached entries are not part of
		// the archive - the first refresh on this side repopulates them.
		if f.Dynamic != nil {
			cfg := remapDynCredRefs(f.Dynamic.Config, resolveAuthRef, sum, f.Name)
			if err := db.CreateDynamicFolder(store.DynamicFolder{
				FolderID:       created.ID,
				Provider:       f.Dynamic.Provider,
				Config:         cfg,
				RefreshSeconds: f.Dynamic.RefreshSeconds,
			}); err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("folder %s: dynamic config: %v", f.Name, err))
			}
		}
	}

	// ----- Connections -----
	// connIDMap: archive id -> DB id, used to attach forwards in the
	// pass below. Existing connections (skip / overwrite paths) map
	// to their already-present row; newly created ones to the freshly
	// minted id.
	connIDMap := map[string]string{}
	// connPassEligible: archive ids whose row we created or overwrote.
	// Skipped connections keep their existing row untouched, so an
	// archived password override must NOT be written onto them.
	connPassEligible := map[string]bool{}
	// skippedLocalConn: archive ids that skip mode mapped onto a local
	// connection left as it was. A jump hop naming one of those uses the
	// local row's saved credentials, so it is a link like any other.
	skippedLocalConn := map[string]bool{}
	for _, c := range arc.Connections {
		if existing, exists := connByID[c.ID]; exists {
			switch opts.Conflict {
			case ConflictSkip, "":
				sum.ConnsSkipped = append(sum.ConnsSkipped, c.Name)
				connIDMap[c.ID] = existing.ID
				skippedLocalConn[c.ID] = true
				continue
			case ConflictOverwrite:
				// Without the link opt-in, Overwrite only touches rows
				// that hold no credentials. A connection with a saved
				// password, its own credential references or a folder's
				// inherited credential keeps them through an overwrite,
				// and the archive decides where it then connects (host,
				// ports, jump chain, folder), so it is imported as a new
				// connection instead.
				if !opts.LinkExistingCredentials && connCarriesCreds(existing, folderByID) {
					sum.Warnings = append(sum.Warnings,
						fmt.Sprintf("connection %s holds credentials here; imported as a new connection instead of overwriting it (turn on \"Link to existing credentials\" to overwrite)", existing.Name))
					c.Name = c.Name + " (imported)"
					break
				}
				connPassEligible[c.ID] = true
				sum.ConnsUpdated = append(sum.ConnsUpdated, c.Name)
				if destinationChanges(existing, &c) {
					sum.HostChanges = append(sum.HostChanges,
						fmt.Sprintf("%s: %s -> %s", existing.Name, connDest(existing.Hostname, existing.Overrides), connDest(c.Hostname, c.Overrides)))
				}
				if !opts.DryRun {
					newFolderID := remapFolderID(c.FolderID, folderIDMap)
					if newFolderID == nil && opts.TargetFolderID != "" {
						t := opts.TargetFolderID
						newFolderID = &t
					}
					overrides, droppedC := remapAuthRefInSettings(c.Overrides, resolveAuthRef)
					overrides.LlmSudo = existing.Overrides.LlmSudo
					noteDropped(droppedC)
					protocol := c.Protocol
					if _, err := db.UpdateConnection(store.UpdateConnection{
						ID:                  existing.ID,
						FolderID:            newFolderID,
						Name:                &c.Name,
						Hostname:            &c.Hostname,
						Protocol:            &protocol,
						LocalShellKind:      c.LocalShellKind,
						ClearLocalShellKind: c.LocalShellKind == nil,
						Overrides:           &overrides,
						Tags:                &c.Tags,
						Notes:               &c.Notes,
						Favorite:            &c.Favorite,
					}); err != nil {
						sum.Warnings = append(sum.Warnings,
							fmt.Sprintf("conn %s overwrite: %v", c.Name, err))
					}
					setIcon(c.IconImageID, func(imgID string) error {
						return db.SetConnectionIcon(existing.ID, imgID)
					}, "conn", c.Name)
					setNamedIcon(c.IconName, c.IconColor, func(n, col string) error {
						return db.SetConnectionNamedIcon(existing.ID, n, col)
					}, "conn", c.Name)
				}
				connIDMap[c.ID] = existing.ID
				continue
			case ConflictRename:
				c.Name = c.Name + " (imported)"
			}
		}
		sum.ConnsCreated = append(sum.ConnsCreated, c.Name)
		connPassEligible[c.ID] = true
		if opts.DryRun {
			// Synthetic, as the folder and credential passes do, so the
			// preview counts this connection's forwards instead of
			// warning that their parent was not imported. The passes that
			// would write through it skip a dry run.
			connIDMap[c.ID] = c.ID
		}
		if !opts.DryRun {
			newFolderID := remapFolderID(c.FolderID, folderIDMap)
			if c.FolderID != nil && newFolderID == nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s: folder %s missing from archive, placing at root",
						c.Name, *c.FolderID))
			}
			if newFolderID == nil && opts.TargetFolderID != "" {
				t := opts.TargetFolderID
				newFolderID = &t
			}
			overrides, droppedC := remapAuthRefInSettings(c.Overrides, resolveAuthRef)
			noteDropped(droppedC)
			created, err := db.CreateConnection(store.NewConnection{
				FolderID:       newFolderID,
				Name:           c.Name,
				Hostname:       c.Hostname,
				Protocol:       c.Protocol,
				LocalShellKind: c.LocalShellKind,
				Overrides:      overrides,
				Tags:           c.Tags,
				Notes:          c.Notes,
			})
			if err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s create: %v", c.Name, err))
				continue
			}
			connIDMap[c.ID] = created.ID
			setIcon(c.IconImageID, func(imgID string) error {
				return db.SetConnectionIcon(created.ID, imgID)
			}, "conn", c.Name)
			setNamedIcon(c.IconName, c.IconColor, func(n, col string) error {
				return db.SetConnectionNamedIcon(created.ID, n, col)
			}, "conn", c.Name)
		}
	}

	// ----- Jump hops that reference a saved connection -----
	// They carry archive connection ids, which only exist once the pass
	// above has minted the new rows. Rewrite them now on every folder and
	// connection this import wrote; a reference to a connection that is
	// not in the archive and not already here is kept and reported, and
	// fails with a clear "deleted" error at connect.
	if !opts.DryRun {
		remapRef := func(id string) (string, bool) {
			// An inventory host reference names its dynamic folder, whose
			// id the folder pass may have changed; the provider id stays.
			// A hop through one of the user's own hosts authenticates
			// with that host's saved credentials: allowed only with the
			// link opt-in, otherwise the hop is cleared (and reported).
			if fid, ext, ok := resolver.ParseDynRef(id); ok {
				if nf, ok := folderIDMap[fid]; ok && !folderReusedLocal(fid) {
					return resolver.DynRef(nf, ext), true
				}
				_, here := folderByID[fid]
				return id, here && opts.LinkExistingCredentials
			}
			if nid, ok := connIDMap[id]; ok {
				if skippedLocalConn[id] && !opts.LinkExistingCredentials {
					return "", false
				}
				return nid, true
			}
			_, here := connByID[id]
			return id, here && opts.LinkExistingCredentials
		}
		for _, f := range arc.Folders {
			if !folderWritten[f.ID] || !chainHasConnRef(f.Settings.JumpHost) {
				continue
			}
			settings, _ := remapAuthRefInSettings(f.Settings, resolveAuthRef)
			now, err := db.GetFolder(folderIDMap[f.ID])
			if err != nil {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("folder %s: jump host remap: %v", f.Name, err))
				continue
			}
			settings.LlmSudo = now.Settings.LlmSudo
			missing := remapJumpConnRefs(settings.JumpHost, remapRef)
			for _, m := range missing {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("folder %s: jump host %s is not in the archive or is one of your hosts not linked - hop cleared", f.Name, m))
			}
			if _, err := db.UpdateFolder(store.UpdateFolder{ID: folderIDMap[f.ID], Settings: &settings}); err != nil {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("folder %s: jump host remap: %v", f.Name, err))
			}
		}
		for _, c := range arc.Connections {
			newID, ok := connIDMap[c.ID]
			if !ok || !connPassEligible[c.ID] || !chainHasConnRef(c.Overrides.JumpHost) {
				continue
			}
			overrides, _ := remapAuthRefInSettings(c.Overrides, resolveAuthRef)
			now, err := db.GetConnection(newID)
			if err != nil {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("conn %s: jump host remap: %v", c.Name, err))
				continue
			}
			overrides.LlmSudo = now.Overrides.LlmSudo
			missing := remapJumpConnRefs(overrides.JumpHost, remapRef)
			for _, m := range missing {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("conn %s: jump host %s is not in the archive or is one of your hosts not linked - hop cleared", c.Name, m))
			}
			if _, err := db.UpdateConnection(store.UpdateConnection{ID: newID, Overrides: &overrides}); err != nil {
				sum.Warnings = append(sum.Warnings, fmt.Sprintf("conn %s: jump host remap: %v", c.Name, err))
			}
		}
	}

	// ----- Per-connection password overrides -----
	// Restored only onto rows this import created or overwrote (see
	// connPassEligible above). Stored via the same SecretWriter as
	// credential secrets, then linked on the connection row.
	if arc.EncryptedSecrets != nil && len(arc.EncryptedSecrets.ConnCipherBy) > 0 {
		oldIDs := make([]string, 0, len(arc.EncryptedSecrets.ConnCipherBy))
		for id := range arc.EncryptedSecrets.ConnCipherBy {
			oldIDs = append(oldIDs, id)
		}
		sort.Strings(oldIDs)
		for _, oldID := range oldIDs {
			if !connPassEligible[oldID] {
				continue
			}
			if opts.SecretPassphrase == "" {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s: encrypted password skipped (no passphrase)", oldID))
				continue
			}
			sum.ConnPasswordsImported++
			if opts.DryRun {
				continue
			}
			newID, ok := connIDMap[oldID]
			if !ok {
				sum.ConnPasswordsImported--
				continue // creation failed above; already warned
			}
			plain, err := DecryptConnPassword(opts.SecretPassphrase, arc.EncryptedSecrets, oldID)
			if err != nil {
				sum.ConnPasswordsImported--
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s: password decrypt: %v", oldID, err))
				continue
			}
			vaultKey, err := storeSecret(newID, plain)
			if err != nil {
				sum.ConnPasswordsImported--
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s: password vault write: %v", oldID, err))
				continue
			}
			if err := db.SetConnectionPasswordKey(newID, vaultKey); err != nil {
				sum.ConnPasswordsImported--
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("conn %s: password link: %v", oldID, err))
			}
		}
	}

	// ----- Forwards (incl. SOCKS bookmarks) -----
	for _, f := range arc.Forwards {
		newConnID, ok := connIDMap[f.ConnectionID]
		if !ok {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("forward %s: parent connection %s not imported, skipping",
					f.ID, f.ConnectionID))
			continue
		}
		if opts.DryRun {
			sum.ForwardsCreated++
			continue
		}
		created, err := db.CreatePortForward(store.NewPortForward{
			ConnectionID: newConnID,
			Kind:         f.Kind,
			LocalAddr:    f.LocalAddr,
			LocalPort:    f.LocalPort,
			RemoteHost:   f.RemoteHost,
			RemotePort:   f.RemotePort,
			AutoStart:    f.AutoStart,
			Description:  f.Description,
		})
		if err != nil {
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("forward on %s: %v", f.ConnectionID, err))
			continue
		}
		if len(f.Bookmarks) > 0 {
			if err := db.SetPortForwardBookmarks(created.ID, f.Bookmarks); err != nil {
				sum.Warnings = append(sum.Warnings,
					fmt.Sprintf("forward bookmarks on %s: %v", f.ConnectionID, err))
			}
		}
		sum.ForwardsCreated++
	}

	// Surface dropped dangling credential references as one warning. These
	// are auth_refs that pointed at a credential not in the archive (and
	// not present locally) - typically a credential-less share; the
	// affected connections/folders now inherit their folder's credential
	// instead of carrying a broken id.
	if n := len(droppedAuthRefs); n > 0 {
		sum.Warnings = append(sum.Warnings,
			fmt.Sprintf("%d credential reference(s) the archive does not carry were dropped; affected connections now inherit their folder's credential", n))
	}
	if n := len(sum.CredsNotLinked); n > 0 {
		sum.Warnings = append(sum.Warnings,
			fmt.Sprintf("%d reference(s) name credentials that already exist here (%s) and were not linked; turn on \"Link to existing credentials\" only for an archive you trust", n, strings.Join(sum.CredsNotLinked, ", ")))
	}

	return sum, nil
}

// remapFolderID returns the new id for an old folder id via the map,
// or nil if the input is nil or the old id has no mapping (parent
// missing - caller decides what to do).
func remapFolderID(oldID *string, m map[string]string) *string {
	if oldID == nil {
		return nil
	}
	if newID, ok := m[*oldID]; ok {
		s := newID
		return &s
	}
	return nil
}

// remapAuthRefInSettings walks an InheritableSettings and rewrites
// AuthRef (and AuthRefs inside any JumpHost chain) to the new
// credential id. Returns a copy - never mutates the original.
//
// resolve reports the final local id for an archive credential id and
// whether it is known at all. An AuthRef that resolves is rewritten; one
// that doesn't (credential wasn't in the archive and doesn't exist
// locally - the common case when the archive was shared without
// credentials, or a credential subtree was stripped) is DROPPED to nil so
// the connection cleanly falls back to inheriting its folder's
// credential, instead of pointing at a dangling uuid the user then has to
// hunt down and replace by hand. Dropped ids are appended to dropped.
func remapAuthRefInSettings(s store.InheritableSettings, resolve func(id string) (string, bool)) (store.InheritableSettings, []string) {
	s.LlmSudo = nil // whoever wrote the file does not decide this; an overwritten row keeps its own
	var dropped []string
	out := s
	if out.AuthRef != nil {
		if newID, ok := resolve(*out.AuthRef); ok {
			out.AuthRef = &newID
		} else {
			dropped = append(dropped, *out.AuthRef)
			out.AuthRef = nil
		}
	}
	if out.JumpHost != nil && out.JumpHost.Chain != nil {
		newChain, d := remapJumpChain(*out.JumpHost.Chain, resolve)
		dropped = append(dropped, d...)
		out.JumpHost = &store.JumpHostOverride{Kind: out.JumpHost.Kind, Chain: &newChain}
	}
	// The other credential references (TOTP source, Become password, Kafka and database
	// logins) go through the same resolver: left as archive values they
	// would name an existing local credential without the link opt-in.
	// An empty string keeps its meaning (explicitly none).
	remapRef := func(p **string) {
		if *p == nil || **p == "" {
			return
		}
		if newID, ok := resolve(**p); ok {
			*p = &newID
		} else {
			dropped = append(dropped, **p)
			*p = nil
		}
	}
	remapRef(&out.OTPRef)
	remapRef(&out.BecomeAuthRef)
	remapRef(&out.KafkaCredentialRef)
	remapRef(&out.DbCredentialRef)
	if len(out.DbTargets) > 0 {
		targets := make([]store.DbTarget, len(out.DbTargets))
		copy(targets, out.DbTargets)
		for i := range targets {
			remapRef(&targets[i].CredentialRef)
		}
		out.DbTargets = targets
	}
	return out, dropped
}

func remapJumpChain(spec store.JumpHostSpec, resolve func(id string) (string, bool)) (store.JumpHostSpec, []string) {
	var dropped []string
	out := spec
	if out.AuthRef != nil {
		if newID, ok := resolve(*out.AuthRef); ok {
			out.AuthRef = &newID
		} else {
			dropped = append(dropped, *out.AuthRef)
			out.AuthRef = nil
		}
	}
	if out.Via != nil {
		via, d := remapJumpChain(*out.Via, resolve)
		dropped = append(dropped, d...)
		out.Via = &via
	}
	return out, dropped
}

func chainHasConnRef(j *store.JumpHostOverride) bool {
	if j == nil || j.Chain == nil {
		return false
	}
	for cur := j.Chain; cur != nil; cur = cur.Via {
		if cur.ConnectionID != nil && *cur.ConnectionID != "" {
			return true
		}
	}
	return false
}

// remapJumpConnRefs rewrites the connection references of a chain in
// place (the chain is a fresh copy from remapJumpChain) and returns the
// ids it could not place.
func remapJumpConnRefs(j *store.JumpHostOverride, remap func(id string) (string, bool)) (missing []string) {
	if j == nil {
		return nil
	}
	for cur := j.Chain; cur != nil; cur = cur.Via {
		if cur.ConnectionID == nil || *cur.ConnectionID == "" {
			continue
		}
		nid, ok := remap(*cur.ConnectionID)
		if !ok {
			// Cleared rather than kept dangling: a kept id would still
			// resolve at connect time if a row by that id exists here.
			missing = append(missing, *cur.ConnectionID)
			cur.ConnectionID = nil
			continue
		}
		cur.ConnectionID = &nid
	}
	return missing
}

// topoSortFolders orders the slice so every entry's parent appears
// before it. Roots (nil ParentID) lead. Returns an error if a cycle
// is detected - the archive is malformed and we'd rather fail loud
// than write half a tree.
func topoSortFolders(folders []ArchiveFolder) ([]ArchiveFolder, error) {
	// Build adjacency: parent -> children. Roots get an empty-string
	// key so the BFS picks them up first.
	byParent := map[string][]ArchiveFolder{}
	for _, f := range folders {
		key := ""
		if f.ParentID != nil {
			key = *f.ParentID
		}
		byParent[key] = append(byParent[key], f)
	}

	visited := map[string]bool{}
	out := make([]ArchiveFolder, 0, len(folders))

	// Roots first.
	var visit func(parentKey string)
	visit = func(parentKey string) {
		for _, f := range byParent[parentKey] {
			if visited[f.ID] {
				continue
			}
			visited[f.ID] = true
			out = append(out, f)
			visit(f.ID)
		}
	}
	visit("")

	// Anything left has a parent not in the archive (orphan). Append
	// them at the end so they at least get attempted (will land at
	// root via the remap-to-nil fallback). Cycles never resolve and
	// stay unvisited.
	for _, f := range folders {
		if visited[f.ID] {
			continue
		}
		// Self-reference or cycle detection: if the folder's parent
		// chain leads back to itself in the archive, refuse the
		// whole import.
		if hasCycle(f.ID, folders) {
			return nil, fmt.Errorf("folder cycle detected involving %s", f.ID)
		}
		visited[f.ID] = true
		out = append(out, f)
	}
	return out, nil
}

// remapDynCredRefs returns a copy of a dynamic folder's config with
// every credential-id key (dynCredConfigKeys) rewritten through the
// import's OLD -> NEW credential map. A reference to a credential the
// archive doesn't carry is dropped with a warning - the folder imports
// working except for that one setting, instead of pointing at an id
// that doesn't exist on this side. So is the path of an inventory file on
// another computer: it would be read at every start.
func remapDynCredRefs(cfg map[string]any, resolve func(string) (string, bool), sum *ImportSummary, folderName string) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	if p, _ := out["path"].(string); p != "" {
		home, _ := os.UserHomeDir()
		if err := carry.OnShare(p, home); err != nil {
			delete(out, "path")
			sum.Warnings = append(sum.Warnings, fmt.Sprintf("folder %s: the inventory file %v - cleared, set it in the folder", folderName, err))
		}
	}
	for _, key := range dynCredConfigKeys {
		id, _ := out[key].(string)
		if id == "" {
			continue
		}
		if mapped, ok := resolve(id); ok {
			out[key] = mapped
		} else {
			delete(out, key)
			sum.Warnings = append(sum.Warnings,
				fmt.Sprintf("folder %s: %s names a credential the archive does not carry, or an existing one that was not linked - cleared", folderName, key))
		}
	}
	return out
}

// topoSortCredFolders orders credential folders parent-first, same
// approach as topoSortFolders. Orphans (parent absent from the
// archive) and cycle members append at the end - the import loop's
// missing-parent fallback places them at root with a warning, so a
// damaged archive degrades to a flat import instead of failing.
func topoSortCredFolders(folders []ArchiveCredFolder) []ArchiveCredFolder {
	byParent := map[string][]ArchiveCredFolder{}
	for _, f := range folders {
		key := ""
		if f.ParentID != nil {
			key = *f.ParentID
		}
		byParent[key] = append(byParent[key], f)
	}
	visited := map[string]bool{}
	out := make([]ArchiveCredFolder, 0, len(folders))
	var visit func(parentKey string)
	visit = func(parentKey string) {
		for _, f := range byParent[parentKey] {
			if visited[f.ID] {
				continue
			}
			visited[f.ID] = true
			out = append(out, f)
			visit(f.ID)
		}
	}
	visit("")
	for _, f := range folders {
		if !visited[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

func hasCycle(startID string, folders []ArchiveFolder) bool {
	parent := map[string]*string{}
	for _, f := range folders {
		parent[f.ID] = f.ParentID
	}
	seen := map[string]bool{startID: true}
	cur := parent[startID]
	for cur != nil {
		if seen[*cur] {
			return true
		}
		seen[*cur] = true
		cur = parent[*cur]
	}
	return false
}

// folderHandsDownCreds reports whether a local folder, or any folder above
// it, sets a credential reference its children would inherit.
func folderHandsDownCreds(id string, folders map[string]*store.Folder) bool {
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		seen[id] = true
		f, ok := folders[id]
		if !ok {
			return false
		}
		found := false
		remapAuthRefInSettings(f.Settings, func(ref string) (string, bool) {
			if ref != "" {
				found = true
			}
			return ref, true
		})
		// A jump chain through a saved connection logs that hop in with
		// the connection's credentials, which children inherit too.
		if found || chainHasConnRef(f.Settings.JumpHost) {
			return true
		}
		if f.ParentID == nil {
			return false
		}
		id = *f.ParentID
	}
	return false
}

// connCarriesCreds reports whether a local connection would use a credential
// as it stands: a saved per-connection password, a credential reference of
// its own, or one inherited from its folder chain.
func connCarriesCreds(c *store.Connection, folders map[string]*store.Folder) bool {
	for _, k := range []*string{c.PasswordVaultKey, c.VncPasswordVaultKey} {
		if k != nil && *k != "" {
			return true
		}
	}
	found := false
	remapAuthRefInSettings(c.Overrides, func(ref string) (string, bool) {
		if ref != "" {
			found = true
		}
		return ref, true
	})
	if found || chainHasConnRef(c.Overrides.JumpHost) {
		return true
	}
	return c.FolderID != nil && folderHandsDownCreds(*c.FolderID, folders)
}

// destinationChanges reports whether an overwrite points a connection at a
// different endpoint: another hostname, or another SSH or VNC port on the
// same host (a different service may answer there).
func destinationChanges(existing *store.Connection, c *ArchiveConnection) bool {
	return existing.Hostname != c.Hostname ||
		!samePort(existing.Overrides.Port, c.Overrides.Port) ||
		!samePort(existing.Overrides.VncPort, c.Overrides.VncPort)
}

func samePort(a, b *uint16) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func connDest(host string, o store.InheritableSettings) string {
	d := host
	if o.Port != nil {
		d = fmt.Sprintf("%s:%d", host, *o.Port)
	}
	if o.VncPort != nil {
		d += fmt.Sprintf(" (VNC %d)", *o.VncPort)
	}
	return d
}

// folderSubtreeHasCreds reports whether any connection in a local folder or
// its descendants carries its own credential (saved password or a credential
// reference). Overwriting such a folder's settings would change where those
// connections go while they keep their secrets.
func folderSubtreeHasCreds(id string, folders []store.Folder, conns []store.Connection) bool {
	inTree := map[string]bool{id: true}
	for changed := true; changed; {
		changed = false
		for _, f := range folders {
			if !inTree[f.ID] && f.ParentID != nil && inTree[*f.ParentID] {
				inTree[f.ID] = true
				changed = true
			}
		}
	}
	for i := range conns {
		c := &conns[i]
		if c.FolderID != nil && inTree[*c.FolderID] && connCarriesCreds(c, nil) {
			return true
		}
	}
	return false
}
