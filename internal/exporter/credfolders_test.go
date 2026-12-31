package exporter

import (
	"path/filepath"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

// Round-trip regression for the flat-credentials import bug: archives
// used to carry credential FolderIDs but no credential-folder section,
// so the importer dropped every credential at the tree root.

func openTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func noSecrets(credID, vaultKey string) ([]byte, bool, error) { return nil, false, nil }
func rejectSecrets(credID string, plain []byte) (string, error) {
	return "", nil
}

func TestCredentialFoldersRoundTrip(t *testing.T) {
	src := openTestDB(t)

	// Tree: Infra/ -> Prod/ -> cred "deploy"; second cred at root.
	infra, err := src.CreateCredentialFolder("Infra", nil)
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	prod, err := src.CreateCredentialFolder("Prod", &infra.ID)
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	deploy, err := src.CreateCredential(store.NewCredential{
		Name: "deploy", Kind: store.CredPassword,
		StorageMode: store.StorageManaged, FolderID: &prod.ID,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	rootCred, err := src.CreateCredential(store.NewCredential{
		Name: "root-cred", Kind: store.CredPassword,
		StorageMode: store.StorageManaged,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	// Connections referencing both creds so the exporter keeps them.
	for _, ref := range []string{deploy.ID, rootCred.ID} {
		r := ref
		if _, err := src.CreateConnection(store.NewConnection{
			Name: "conn-" + r[:8], Hostname: "h",
			Overrides: store.InheritableSettings{AuthRef: &r},
		}); err != nil {
			t.Fatalf("create conn: %v", err)
		}
	}

	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(arc.CredentialFolders) != 2 {
		t.Fatalf("want 2 credential folders in archive, got %d", len(arc.CredentialFolders))
	}

	dst := openTestDB(t)
	sum, err := Apply(dst, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(sum.CredFoldersCreated) != 2 {
		t.Fatalf("want 2 cred folders created, got %v (skipped %v)", sum.CredFoldersCreated, sum.CredFoldersSkipped)
	}

	folders, _ := dst.ListCredentialFolders()
	byName := map[string]store.CredentialFolder{}
	for _, f := range folders {
		byName[f.Name] = f
	}
	prodDst, ok := byName["Prod"]
	if !ok {
		t.Fatalf("Prod folder missing after import")
	}
	if prodDst.ParentID == nil || *prodDst.ParentID != byName["Infra"].ID {
		t.Fatalf("Prod should be child of Infra, got parent %v", prodDst.ParentID)
	}

	creds, _ := dst.ListCredentials()
	for _, c := range creds {
		switch c.Name {
		case "deploy":
			if c.FolderID == nil || *c.FolderID != prodDst.ID {
				t.Fatalf("deploy should sit in Prod, got %v", c.FolderID)
			}
		case "root-cred":
			if c.FolderID != nil {
				t.Fatalf("root-cred should stay at root, got %v", *c.FolderID)
			}
		}
	}

	// Re-import into the same DB: folders dedupe by name+parent, no
	// duplicates created.
	sum2, err := Apply(dst, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if len(sum2.CredFoldersCreated) != 0 {
		t.Fatalf("re-import should create no cred folders, created %v", sum2.CredFoldersCreated)
	}
	folders2, _ := dst.ListCredentialFolders()
	if len(folders2) != 2 {
		t.Fatalf("re-import duplicated folders: %d", len(folders2))
	}
}

// Pre-section archives (no credential_folders) must keep importing -
// credentials land flat, exactly the old behaviour, no FK failures.
func TestLegacyArchiveWithoutCredFolders(t *testing.T) {
	dst := openTestDB(t)
	ghost := "no-such-folder"
	arc := &Archive{
		SchemaVersion: 1,
		Credentials: []ArchiveCredential{{
			ID: "c1", Name: "legacy", Kind: store.CredPassword,
			StorageMode: store.StorageManaged, FolderID: &ghost,
		}},
	}
	sum, err := Apply(dst, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(sum.CredsCreated) != 1 {
		t.Fatalf("want 1 cred created, got %v", sum.CredsCreated)
	}
	creds, _ := dst.ListCredentials()
	if len(creds) != 1 || creds[0].FolderID != nil {
		t.Fatalf("legacy cred should land flat, got %+v", creds)
	}
}

// Dynamic folders: provider config must travel with the folder and the
// API-token credential it references must be exported + remapped.
func TestDynamicFolderRoundTrip(t *testing.T) {
	src := openTestDB(t)

	token, err := src.CreateCredential(store.NewCredential{
		Name: "pve-token", Kind: store.CredAPIToken,
		StorageMode: store.StorageManaged,
		Config:      map[string]any{"token_id": "root@pam!ssh-tool"},
	})
	if err != nil {
		t.Fatalf("create token cred: %v", err)
	}
	folder, err := src.CreateFolder(store.NewFolder{Name: "PVE Cluster"})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	if err := src.CreateDynamicFolder(store.DynamicFolder{
		FolderID: folder.ID,
		Provider: "proxmox",
		Config: map[string]any{
			"base_url":                "https://192.0.2.10:8006",
			"api_token_credential_id": token.ID,
		},
		RefreshSeconds: 600,
	}); err != nil {
		t.Fatalf("create dyn folder: %v", err)
	}

	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(arc.Folders) != 1 || arc.Folders[0].Dynamic == nil {
		t.Fatalf("archive folder should carry dynamic config: %+v", arc.Folders)
	}
	if len(arc.Credentials) != 1 || arc.Credentials[0].Name != "pve-token" {
		t.Fatalf("token credential should be exported via dyn config ref, got %+v", arc.Credentials)
	}

	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatalf("apply: %v", err)
	}
	dyns, _ := dst.ListDynamicFolders()
	if len(dyns) != 1 {
		t.Fatalf("want 1 dynamic folder after import, got %d", len(dyns))
	}
	if dyns[0].Provider != "proxmox" || dyns[0].RefreshSeconds != 600 {
		t.Fatalf("dyn config mangled: %+v", dyns[0])
	}
	creds, _ := dst.ListCredentials()
	if len(creds) != 1 {
		t.Fatalf("want 1 cred, got %d", len(creds))
	}
	if got, _ := dyns[0].Config["api_token_credential_id"].(string); got != creds[0].ID {
		t.Fatalf("api_token_credential_id should remap to %s, got %q", creds[0].ID, got)
	}
	if got, _ := dyns[0].Config["base_url"].(string); got != "https://192.0.2.10:8006" {
		t.Fatalf("base_url lost: %q", got)
	}
}

// Per-connection password overrides (password on the row, no
// credential entry) must travel inside the encrypted block and be
// restored + relinked on import - but never onto skipped rows.
func TestConnPasswordRoundTrip(t *testing.T) {
	src := openTestDB(t)
	conn, err := src.CreateConnection(store.NewConnection{
		Name: "web-01", Hostname: "192.0.2.10",
	})
	if err != nil {
		t.Fatalf("create conn: %v", err)
	}
	if err := src.SetConnectionPasswordKey(conn.ID, "conn_pass:"+conn.ID); err != nil {
		t.Fatalf("set pass key: %v", err)
	}

	fetch := func(id, vaultKey string) ([]byte, bool, error) {
		if vaultKey == "conn_pass:"+conn.ID {
			return []byte("s3cret"), true, nil
		}
		return nil, false, nil
	}
	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, fetch)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if arc.EncryptedSecrets == nil || len(arc.EncryptedSecrets.ConnCipherBy) != 1 {
		t.Fatalf("conn password not sealed: %+v", arc.EncryptedSecrets)
	}
	if plain, err := DecryptConnPassword("pw", arc.EncryptedSecrets, conn.ID); err != nil || string(plain) != "s3cret" {
		t.Fatalf("decrypt: %q %v", plain, err)
	}

	// Import into a fresh DB: password lands in the writer + row link.
	dst := openTestDB(t)
	written := map[string]string{}
	writer := func(id string, plain []byte) (string, error) {
		written[id] = string(plain)
		return "imp:" + id, nil
	}
	sum, err := Apply(dst, arc, ImportOptions{SecretPassphrase: "pw"}, writer)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if sum.ConnPasswordsImported != 1 {
		t.Fatalf("want 1 conn password imported, got %+v", sum)
	}
	conns, _ := dst.ListConnections(nil)
	if len(conns) != 1 {
		t.Fatalf("want 1 conn, got %d", len(conns))
	}
	if conns[0].PasswordVaultKey == nil || *conns[0].PasswordVaultKey != "imp:"+conns[0].ID {
		t.Fatalf("password key not linked: %+v", conns[0].PasswordVaultKey)
	}
	if written[conns[0].ID] != "s3cret" {
		t.Fatalf("password not written to vault: %v", written)
	}

	// Dry-run reports the count without writing.
	dry := openTestDB(t)
	dryWritten := 0
	sumDry, err := Apply(dry, arc, ImportOptions{SecretPassphrase: "pw", DryRun: true}, func(string, []byte) (string, error) {
		dryWritten++
		return "x", nil
	})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if sumDry.ConnPasswordsImported != 1 || dryWritten != 0 {
		t.Fatalf("dry-run should count 1 / write 0, got %d / %d", sumDry.ConnPasswordsImported, dryWritten)
	}

	// Import back into the SOURCE db with ConflictSkip: the archive id
	// matches the existing row there, the row is skipped, and the
	// password must not be touched (skip = keep existing rows).
	written2 := 0
	sum2, err := Apply(src, arc, ImportOptions{SecretPassphrase: "pw", Conflict: ConflictSkip}, func(string, []byte) (string, error) {
		written2++
		return "y", nil
	})
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if len(sum2.ConnsSkipped) != 1 {
		t.Fatalf("conn should be skipped by id, got %+v", sum2)
	}
	if sum2.ConnPasswordsImported != 0 || written2 != 0 {
		t.Fatalf("skip must not restore passwords, got %d / %d", sum2.ConnPasswordsImported, written2)
	}
	srcConn, err := src.GetConnection(conn.ID)
	if err != nil {
		t.Fatalf("get src conn: %v", err)
	}
	if srcConn.PasswordVaultKey == nil || *srcConn.PasswordVaultKey != "conn_pass:"+conn.ID {
		t.Fatalf("skip changed the existing password link: %v", srcConn.PasswordVaultKey)
	}
}

// Custom icons (icon_image_id + image blobs) must travel in the
// archive and remap on import; StripIcon must drop both refs and
// blobs.
func TestIconRoundTrip(t *testing.T) {
	src := openTestDB(t)
	png := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4}
	imgID, err := src.PutImage(png, "image/png")
	if err != nil {
		t.Fatalf("put image: %v", err)
	}
	folder, _ := src.CreateFolder(store.NewFolder{Name: "Infra"})
	conn, _ := src.CreateConnection(store.NewConnection{Name: "web-01", Hostname: "h", FolderID: &folder.ID})
	if err := src.SetFolderIcon(folder.ID, imgID); err != nil {
		t.Fatalf("set folder icon: %v", err)
	}
	if err := src.SetConnectionIcon(conn.ID, imgID); err != nil {
		t.Fatalf("set conn icon: %v", err)
	}

	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// Shared icon: one blob, two references.
	if len(arc.Images) != 1 || arc.Images[0].ID != imgID {
		t.Fatalf("want 1 image in archive, got %+v", arc.Images)
	}
	if arc.Folders[0].IconImageID == nil || arc.Connections[0].IconImageID == nil {
		t.Fatalf("icon refs missing: %+v %+v", arc.Folders[0], arc.Connections[0])
	}

	dst := openTestDB(t)
	sum, err := Apply(dst, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if sum.ImagesImported != 1 {
		t.Fatalf("want 1 image imported, got %+v", sum)
	}
	folders, _ := dst.ListFolders()
	conns, _ := dst.ListConnections(nil)
	if folders[0].IconImageID == nil || conns[0].IconImageID == nil {
		t.Fatalf("icons not linked after import: %+v %+v", folders[0].IconImageID, conns[0].IconImageID)
	}
	if *folders[0].IconImageID != *conns[0].IconImageID {
		t.Fatalf("shared icon should map to one image row")
	}
	mime, data, ok, _ := dst.GetImage(*conns[0].IconImageID)
	if !ok || mime != "image/png" || len(data) != len(png) {
		t.Fatalf("image content mangled: %v %s %d", ok, mime, len(data))
	}

	// Re-import: PutImage dedupes by md5 - still one image row.
	if _, err := Apply(dst, arc, ImportOptions{Conflict: ConflictRename}, rejectSecrets); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	imgs, _ := dst.ListImageIDs()
	if len(imgs) != 1 {
		t.Fatalf("re-import duplicated images: %d", len(imgs))
	}

	// StripIcon: no refs, no blobs.
	arcStripped, err := Build(src, nil, nil, Options{StripIcon: true}, noSecrets)
	if err != nil {
		t.Fatalf("build stripped: %v", err)
	}
	if len(arcStripped.Images) != 0 {
		t.Fatalf("StripIcon left image blobs: %d", len(arcStripped.Images))
	}
	if arcStripped.Folders[0].IconImageID != nil || arcStripped.Connections[0].IconImageID != nil {
		t.Fatalf("StripIcon left icon refs")
	}
}

// A connection whose auth_ref points at a credential NOT in the archive
// (credential-less share, or a stripped credential subtree) must import
// with auth_ref DROPPED to nil - inherit from the folder - not left as a
// dangling uuid the user has to hunt down and replace by hand.
func TestDanglingAuthRefDroppedToInherit(t *testing.T) {
	src := openTestDB(t)
	cred, err := src.CreateCredential(store.NewCredential{
		Name: "deploy", Kind: store.CredPassword, StorageMode: store.StorageManaged,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	ref := cred.ID
	conn, err := src.CreateConnection(store.NewConnection{
		Name: "web-01", Hostname: "h",
		Overrides: store.InheritableSettings{AuthRef: &ref},
	})
	if err != nil {
		t.Fatalf("create conn: %v", err)
	}
	_ = conn

	// Export WITHOUT credentials - the auth_ref rides along but the
	// credential itself does not.
	arc, err := Build(src, nil, nil, Options{IncludeCredentials: false}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(arc.Connections) != 1 || arc.Connections[0].Overrides.AuthRef == nil {
		t.Fatalf("archive should carry the auth_ref: %+v", arc.Connections)
	}

	// Import into a fresh DB that has never seen this credential id.
	dst := openTestDB(t)
	sum, err := Apply(dst, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	conns, _ := dst.ListConnections(nil)
	if len(conns) != 1 {
		t.Fatalf("want 1 conn, got %d", len(conns))
	}
	if conns[0].Overrides.AuthRef != nil {
		t.Fatalf("dangling auth_ref should be dropped to nil (inherit), got %q", *conns[0].Overrides.AuthRef)
	}
	// The drop should surface as a warning.
	found := false
	for _, w := range sum.Warnings {
		if strings.Contains(w, "credential reference") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a dropped-credential warning, got %v", sum.Warnings)
	}
}

// A local-shell connection round-trips: protocol + local_shell_kind
// survive export/import; StripLocal drops it entirely.
func TestLocalShellConnectionRoundTrip(t *testing.T) {
	src := openTestDB(t)
	kind := "wsl"
	if _, err := src.CreateConnection(store.NewConnection{
		Name: "telnet-sw1", Protocol: "local", LocalShellKind: &kind,
		Overrides: store.InheritableSettings{InitialCommand: strptr("telnet 10.0.0.5")},
	}); err != nil {
		t.Fatalf("create local conn: %v", err)
	}
	if _, err := src.CreateConnection(store.NewConnection{
		Name: "web-01", Hostname: "h",
	}); err != nil {
		t.Fatalf("create ssh conn: %v", err)
	}

	// Default export keeps both; protocol/kind survive.
	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatalf("apply: %v", err)
	}
	conns, _ := dst.ListConnections(nil)
	var local *store.Connection
	for i := range conns {
		if conns[i].Protocol == "local" {
			local = &conns[i]
		}
	}
	if local == nil {
		t.Fatalf("local connection missing after import: %+v", conns)
	}
	if local.LocalShellKind == nil || *local.LocalShellKind != "wsl" {
		t.Fatalf("local_shell_kind lost: %+v", local.LocalShellKind)
	}
	if local.Overrides.InitialCommand == nil || *local.Overrides.InitialCommand != "telnet 10.0.0.5" {
		t.Fatalf("initial command lost: %+v", local.Overrides.InitialCommand)
	}

	// StripLocal drops it - only the SSH connection survives.
	arcStripped, err := Build(src, nil, nil, Options{StripLocal: true}, noSecrets)
	if err != nil {
		t.Fatalf("build stripped: %v", err)
	}
	if len(arcStripped.Connections) != 1 || arcStripped.Connections[0].Protocol == "local" {
		t.Fatalf("StripLocal should leave only the SSH connection, got %+v", arcStripped.Connections)
	}
}

// Whether the LLM may use sudo is the importer's own choice.
func TestLlmSudoIsNotImported(t *testing.T) {
	src, on := openTestDB(t), true
	set := store.InheritableSettings{LlmSudo: &on}
	f, err := src.CreateFolder(store.NewFolder{Name: "f", Settings: set})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "web-01", Hostname: "h", Overrides: set}); err != nil {
		t.Fatal(err)
	}
	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	conns, _ := dst.ListConnections(nil)
	folders, _ := dst.ListFolders()
	if len(conns) != 1 || len(folders) != 1 || conns[0].Overrides.LlmSudo != nil || folders[0].Settings.LlmSudo != nil {
		t.Errorf("%+v %+v", conns, folders)
	}
}

// Overwritten rows keep what the user chose here.
func TestLlmSudoSurvivesOverwrite(t *testing.T) {
	db, on, off := openTestDB(t), true, false
	jump, err := db.CreateConnection(store.NewConnection{Name: "jump", Hostname: "j"})
	if err != nil {
		t.Fatal(err)
	}
	// With a jump host the import writes the row twice.
	set := func(v *bool) store.InheritableSettings {
		return store.InheritableSettings{LlmSudo: v, JumpHost: &store.JumpHostOverride{Kind: "chain",
			Chain: &store.JumpHostSpec{Hostname: "j", ConnectionID: &jump.ID}}}
	}
	f, err := db.CreateFolder(store.NewFolder{Name: "f", Settings: set(&off)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "web-01", Hostname: "h", Overrides: set(&on)})
	if err != nil {
		t.Fatal(err)
	}
	arc, err := Build(db, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	fs, cs := set(&on), set(&off)
	if _, err := db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &fs}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &cs}); err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite, LinkExistingCredentials: true}, rejectSecrets)
	if err != nil || len(sum.FoldersUpdated) != 1 || len(sum.ConnsUpdated) != 2 {
		t.Fatalf("not overwritten: %+v %v", sum, err)
	}
	c, _ = db.GetConnection(c.ID)
	f, _ = db.GetFolder(f.ID)
	if cv, fv := c.Overrides.LlmSudo, f.Settings.LlmSudo; cv == nil || *cv || fv == nil || !*fv {
		t.Errorf("connection %v, folder %v", cv, fv)
	}
}

func strptr(s string) *string { return &s }

// Built-in (lucide) named icons + palette colour must travel in the
// archive and restore on import; StripIcon must drop them too.
func TestNamedIconRoundTrip(t *testing.T) {
	src := openTestDB(t)
	folder, _ := src.CreateFolder(store.NewFolder{Name: "Infra"})
	conn, _ := src.CreateConnection(store.NewConnection{Name: "web-01", Hostname: "h", FolderID: &folder.ID})
	if err := src.SetFolderNamedIcon(folder.ID, "server", "blue"); err != nil {
		t.Fatalf("set folder named icon: %v", err)
	}
	if err := src.SetConnectionNamedIcon(conn.ID, "database", "green"); err != nil {
		t.Fatalf("set conn named icon: %v", err)
	}

	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if arc.Folders[0].IconName == nil || *arc.Folders[0].IconName != "server" || arc.Folders[0].IconColor == nil || *arc.Folders[0].IconColor != "blue" {
		t.Fatalf("folder named icon not in archive: %+v", arc.Folders[0])
	}
	if arc.Connections[0].IconName == nil || *arc.Connections[0].IconName != "database" {
		t.Fatalf("conn named icon not in archive: %+v", arc.Connections[0])
	}

	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatalf("apply: %v", err)
	}
	folders, _ := dst.ListFolders()
	if len(folders) != 1 || folders[0].IconName == nil || *folders[0].IconName != "server" || folders[0].IconColor == nil || *folders[0].IconColor != "blue" {
		t.Fatalf("folder named icon lost on import: %+v", folders)
	}
	conns, _ := dst.ListConnections(nil)
	if len(conns) != 1 || conns[0].IconName == nil || *conns[0].IconName != "database" || conns[0].IconColor == nil || *conns[0].IconColor != "green" {
		t.Fatalf("conn named icon lost on import: %+v", conns)
	}

	// StripIcon drops the named icons from the archive.
	arcStripped, err := Build(src, nil, nil, Options{StripIcon: true}, noSecrets)
	if err != nil {
		t.Fatalf("build stripped: %v", err)
	}
	if arcStripped.Folders[0].IconName != nil || arcStripped.Connections[0].IconName != nil {
		t.Fatalf("StripIcon left named icons: %+v %+v", arcStripped.Folders[0], arcStripped.Connections[0])
	}
}

// A jump hop that references a saved bastion connection carries the archive
// id; on import it must point at the bastion's NEW row, in a folder's chain
// as well as a connection's.
func TestJumpConnectionRefRoundTrip(t *testing.T) {
	src := openTestDB(t)
	bastion, err := src.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ref := func() *store.JumpHostOverride {
		id := bastion.ID
		return &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{ConnectionID: &id}}
	}
	if _, err := src.CreateFolder(store.NewFolder{Name: "behind", Settings: store.InheritableSettings{JumpHost: ref()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateConnection(store.NewConnection{Name: "db", Hostname: "db.example.com",
		Overrides: store.InheritableSettings{JumpHost: ref()}}); err != nil {
		t.Fatal(err)
	}
	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}

	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	conns, _ := dst.ListConnections(nil)
	var newBastion, db *store.Connection
	for i := range conns {
		switch conns[i].Name {
		case "bastion":
			newBastion = &conns[i]
		case "db":
			db = &conns[i]
		}
	}
	if newBastion == nil || db == nil {
		t.Fatalf("imported connections: %+v", conns)
	}
	if got := *db.Overrides.JumpHost.Chain.ConnectionID; got != newBastion.ID {
		t.Errorf("connection ref = %s, want new bastion id %s", got, newBastion.ID)
	}
	folders, _ := dst.ListFolders()
	if len(folders) != 1 || *folders[0].Settings.JumpHost.Chain.ConnectionID != newBastion.ID {
		t.Errorf("folder ref not remapped: %+v", folders)
	}
}

// A credential used only by a hop of a jump chain - the bastion's login,
// several hops deep - goes into the archive and the imported chain points
// at the imported copy.
func TestJumpHopCredentialExported(t *testing.T) {
	src := openTestDB(t)
	inner, err := src.CreateCredential(store.NewCredential{Name: "inner-hop", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	outer, err := src.CreateCredential(store.NewCredential{Name: "outer-hop", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	chain := &store.JumpHostSpec{Hostname: "bastion2.example.com", AuthRef: &inner.ID,
		Via: &store.JumpHostSpec{Hostname: "bastion1.example.com", AuthRef: &outer.ID}}
	if _, err := src.CreateConnection(store.NewConnection{Name: "behind", Hostname: "h.example.com",
		Overrides: store.InheritableSettings{JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: chain}}}); err != nil {
		t.Fatal(err)
	}
	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range arc.Credentials {
		names[c.Name] = true
	}
	if !names["inner-hop"] || !names["outer-hop"] {
		t.Fatalf("jump hop credentials not exported: %v", names)
	}
	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	conns, _ := dst.ListConnections(nil)
	if len(conns) != 1 || conns[0].Overrides.JumpHost == nil {
		t.Fatalf("connection or its chain missing: %+v", conns)
	}
	hop := conns[0].Overrides.JumpHost.Chain
	if hop == nil || hop.AuthRef == nil || hop.Via == nil || hop.Via.AuthRef == nil {
		t.Fatalf("a hop lost its login on import: %+v", hop)
	}
	got, _ := dst.GetCredential(*hop.Via.AuthRef)
	if got == nil || got.Name != "outer-hop" {
		t.Fatalf("outer hop points at %+v", got)
	}
	got, _ = dst.GetCredential(*hop.AuthRef)
	if got == nil || got.Name != "inner-hop" {
		t.Fatalf("inner hop points at %+v", got)
	}
}

// A dry run counts the forwards of the connections it would create, without
// warning that their parent was "not imported".
func TestDryRunCountsForwardsOfNewConnections(t *testing.T) {
	src := openTestDB(t)
	c, err := src.CreateConnection(store.NewConnection{Name: "web", Hostname: "web.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	port, rport, host := uint16(8080), uint16(80), "127.0.0.1"
	if _, err := src.CreatePortForward(store.NewPortForward{ConnectionID: c.ID, Kind: "local", LocalPort: &port, RemoteHost: &host, RemotePort: &rport}); err != nil {
		t.Fatal(err)
	}
	arc, err := Build(src, nil, nil, Options{}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(arc.Forwards) != 1 {
		t.Fatalf("forwards in archive: %d", len(arc.Forwards))
	}
	dst := openTestDB(t)
	sum, err := Apply(dst, arc, ImportOptions{DryRun: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if sum.ForwardsCreated != 1 {
		t.Fatalf("dry run counted %d forwards, warnings %v", sum.ForwardsCreated, sum.Warnings)
	}
	for _, w := range sum.Warnings {
		if strings.Contains(w, "not imported") {
			t.Fatalf("dry run warned: %s", w)
		}
	}
	if conns, _ := dst.ListConnections(nil); len(conns) != 0 {
		t.Fatalf("dry run wrote %d connections", len(conns))
	}
}

// A file on another computer that an archive names is not taken over, and the
// preview says so too.
func TestPathsOnOtherComputersAreCleared(t *testing.T) {
	src := openTestDB(t)
	key, err := src.CreateCredential(store.NewCredential{Name: "k", Kind: store.CredKey, StorageMode: store.StorageFileRef,
		Config: map[string]any{"key_path": `\\host.example.com\share\id`, "comment": "c"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"there": "//host.example.com/share/hosts.ini", "here": "/srv/hosts.ini"} {
		f, err := src.CreateFolder(store.NewFolder{Name: name, Settings: store.InheritableSettings{AuthRef: &key.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if err := src.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "ansible", Config: map[string]any{"path": path}}); err != nil {
			t.Fatal(err)
		}
	}
	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	dst := openTestDB(t)
	for _, dry := range []bool{true, false} {
		sum, err := Apply(dst, arc, ImportOptions{DryRun: dry}, rejectSecrets)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, w := range sum.Warnings {
			if strings.Contains(w, "another computer") {
				n++
			}
		}
		if n != 2 {
			t.Errorf("dry run %v: %d warnings in %q", dry, n, sum.Warnings)
		}
	}
	sum, err := Apply(src, arc, ImportOptions{DryRun: true, Conflict: ConflictOverwrite, LinkExistingCredentials: true}, rejectSecrets)
	if err != nil || len(sum.FoldersUpdated) != 2 || !strings.Contains(strings.Join(sum.Warnings, " "), "the inventory file") {
		t.Errorf("overwrite preview: %v %+v", err, sum)
	}
	dyns, _ := dst.ListDynamicFolders()
	paths := map[any]int{}
	for _, d := range dyns {
		paths[d.Config["path"]]++
	}
	if len(dyns) != 2 || paths["/srv/hosts.ini"] != 1 || paths[nil] != 1 {
		t.Errorf("paths: %v", paths)
	}
	creds, _ := dst.ListCredentials()
	if len(creds) != 1 || creds[0].Config["key_path"] != nil || creds[0].Config["comment"] != "c" {
		t.Errorf("credential: %+v", creds)
	}
}

// Every login a connection or folder names travels, not only its own: the item
// its codes come from, and those of Kafka and the databases.
func TestOtherCredentialRolesRoundTrip(t *testing.T) {
	src := openTestDB(t)
	cred := func(name string) *string {
		c, err := src.CreateCredential(store.NewCredential{Name: name, Kind: store.CredPassword, StorageMode: store.StorageManaged})
		if err != nil {
			t.Fatal(err)
		}
		return &c.ID
	}
	roles := func(p string) store.InheritableSettings {
		return store.InheritableSettings{AuthRef: cred(p + "login"), OTPRef: cred(p + "otp"), BecomeAuthRef: cred(p + "become"), KafkaCredentialRef: cred(p + "kafka"),
			DbCredentialRef: cred(p + "db"), DbTargets: []store.DbTarget{{Name: "one", CredentialRef: cred(p + "target")}}}
	}
	cred("unused")
	f, err := src.CreateFolder(store.NewFolder{Name: "f", Settings: roles("folder ")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "c", Hostname: "h.example.com", Overrides: roles("conn ")}); err != nil {
		t.Fatal(err)
	}
	arc, err := Build(src, nil, nil, Options{IncludeCredentials: true, Passphrase: "pw"}, noSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(arc.Credentials) != 12 {
		t.Errorf("%d credentials in the archive, want 12", len(arc.Credentials))
	}
	dst := openTestDB(t)
	if _, err := Apply(dst, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	check := func(p string, s store.InheritableSettings) {
		t.Helper()
		got := map[string]*string{"login": s.AuthRef, "otp": s.OTPRef, "become": s.BecomeAuthRef, "kafka": s.KafkaCredentialRef, "db": s.DbCredentialRef}
		if len(s.DbTargets) == 1 {
			got["target"] = s.DbTargets[0].CredentialRef
		}
		for _, role := range []string{"login", "otp", "become", "kafka", "db", "target"} {
			if got[role] == nil {
				t.Errorf("%s%s: no credential", p, role)
			} else if c, err := dst.GetCredential(*got[role]); err != nil || c.Name != p+role {
				t.Errorf("%s%s: %+v %v", p, role, c, err)
			}
		}
	}
	folders, err := dst.ListFolders()
	if err != nil || len(folders) != 1 {
		t.Fatal(folders, err)
	}
	check("folder ", folders[0].Settings)
	check("conn ", onlyConn(t, dst, "c").Overrides)
}
