package exporter

import (
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

// An archive is untrusted input: a credential id it names must not be
// enough to point an imported host at a secret that already exists in
// the store. Linking needs ImportOptions.LinkExistingCredentials.
func linkExistingFixture(t *testing.T) (*store.DB, *Archive, string, string) {
	t.Helper()
	db := openTestDB(t)
	pw, err := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := db.CreateCredential(store.NewCredential{Name: "local-token", Kind: store.CredAPIToken, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	text := `{"schema_version":1,
"folders":[{"id":"fx","name":"Lab","settings":{},"dynamic":{"provider":"proxmox","refresh_seconds":60,"config":{"base_url":"https://dyn.example.com:8006","api_token_credential_id":"` + tok.ID + `"}}}],
"credentials":[{"id":"` + tok.ID + `","name":"harmless","kind":"password","storage_mode":"managed"}],
"connections":[{"id":"cx","name":"db","hostname":"host.example.com","overrides":{"auth_ref":"` + pw.ID + `"}}]}`
	arc, err := Decode(text)
	if err != nil {
		t.Fatal(err)
	}
	return db, arc, pw.ID, tok.ID
}

func importedState(t *testing.T, db *store.DB) (authRef string, dynToken string) {
	t.Helper()
	if c := onlyConn(t, db, "db"); c.Overrides.AuthRef != nil {
		authRef = *c.Overrides.AuthRef
	}
	dyns, err := db.ListDynamicFolders()
	if err != nil {
		t.Fatal(err)
	}
	if len(dyns) != 1 {
		t.Fatalf("want exactly one imported dynamic folder, got %d", len(dyns))
	}
	dynToken, _ = dyns[0].Config["api_token_credential_id"].(string)
	return
}

func TestImportDoesNotLinkExistingCredentialsByDefault(t *testing.T) {
	db, arc, _, _ := linkExistingFixture(t)

	dry, err := Apply(db, arc, ImportOptions{DryRun: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.CredsNotLinked) != 2 {
		t.Fatalf("dry run should report both local credentials as not linked, got %v", dry.CredsNotLinked)
	}
	if !strings.Contains(strings.Join(dry.Warnings, "\n"), "Link to existing credentials") {
		t.Fatalf("dry run should warn about the link option, warnings=%v", dry.Warnings)
	}

	if _, err := Apply(db, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	authRef, dynToken := importedState(t, db)
	if authRef != "" {
		t.Fatalf("imported connection must not use the existing local credential, auth_ref=%q", authRef)
	}
	if dynToken != "" {
		t.Fatalf("imported dynamic folder must not use the existing local token, got %q", dynToken)
	}
}

func TestImportLinksExistingCredentialsWhenAsked(t *testing.T) {
	db, arc, pwID, tokID := linkExistingFixture(t)
	sum, err := Apply(db, arc, ImportOptions{LinkExistingCredentials: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.CredsLinked) != 2 || len(sum.CredsNotLinked) != 0 {
		t.Fatalf("linked=%v notLinked=%v", sum.CredsLinked, sum.CredsNotLinked)
	}
	authRef, dynToken := importedState(t, db)
	if authRef != pwID || dynToken != tokID {
		t.Fatalf("opt-in should link: auth_ref=%q (want %q), token=%q (want %q)", authRef, pwID, dynToken, tokID)
	}
}

func TestOverwriteReportsHostChange(t *testing.T) {
	db := openTestDB(t)
	c, err := db.CreateConnection(store.NewConnection{Name: "web", Hostname: "old.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	arc, err := Decode(`{"schema_version":1,"connections":[{"id":"` + c.ID + `","name":"web","hostname":"new.example.com"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite, DryRun: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.HostChanges) != 1 || !strings.Contains(sum.HostChanges[0], "old.example.com -> new.example.com") {
		t.Fatalf("host change not reported: %v", sum.HostChanges)
	}
}

// Archive KDF parameters are bounded before argon2 runs: zero values used
// to panic and a huge memory value was a fatal out-of-memory.
func TestDecryptRejectsOutOfRangeKDF(t *testing.T) {
	for _, b := range []EncryptedSecretBlock{
		{KDF: "argon2id", Salt: "AAAAAAAAAAAAAAAAAAAAAA==", MemoryKiB: 64, Iterations: 1, Parallel: 0},
		{KDF: "argon2id", Salt: "AAAAAAAAAAAAAAAAAAAAAA==", MemoryKiB: 64, Iterations: 0, Parallel: 1},
		{KDF: "argon2id", Salt: "AAAAAAAAAAAAAAAAAAAAAA==", MemoryKiB: 8 * 1024 * 1024, Iterations: 1, Parallel: 1},
		{KDF: "argon2id", Salt: "AAAAAAAAAAAAAAAAAAAAAA==", MemoryKiB: 64, Iterations: 1 << 20, Parallel: 1},
	} {
		b.CipherBy = map[string]string{"c1": "AAAA"}
		blk := b
		if _, err := DecryptSecret("pw", &blk, "c1"); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("params t=%d m=%d p=%d: want out-of-range error, got %v", b.Iterations, b.MemoryKiB, b.Parallel, err)
		}
	}
}

// OTP, Kafka and database credential references follow the same rule as
// auth_ref: an existing local id is not linked without the opt-in.
func TestImportOtherCredentialRefsNotLinked(t *testing.T) {
	db := openTestDB(t)
	pw, err := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	id := pw.ID
	arc, err := Decode(`{"schema_version":1,"connections":[{"id":"cx","name":"k","hostname":"h.example.com","overrides":{
"otp_ref":"` + id + `","become_auth_ref":"` + id + `","kafka_credential_ref":"` + id + `","db_credential_ref":"` + id + `",
"db_targets":[{"id":"t1","name":"prod","credential_ref":"` + id + `"}]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := Apply(db, arc, ImportOptions{}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	o := onlyConn(t, db, "k").Overrides
	if o.OTPRef != nil || o.BecomeAuthRef != nil || o.KafkaCredentialRef != nil || o.DbCredentialRef != nil {
		t.Fatalf("refs kept: otp=%v kafka=%v db=%v", o.OTPRef, o.KafkaCredentialRef, o.DbCredentialRef)
	}
	if len(o.DbTargets) != 1 || o.DbTargets[0].CredentialRef != nil {
		t.Fatalf("db target credential kept: %+v", o.DbTargets)
	}
	if len(sum.CredsNotLinked) != 1 {
		t.Fatalf("want the local credential reported once as not linked, got %v", sum.CredsNotLinked)
	}
	for _, w := range sum.Warnings {
		if strings.Contains(w, "does not carry were dropped") {
			t.Fatalf("a refused local link must not be reported as missing from the archive: %q", w)
		}
	}
}

// A skipped local folder that passes a credential down is not reused as the
// parent of new archive rows unless linking is on.
func TestImportDoesNotNestUnderCredentialFolder(t *testing.T) {
	db := openTestDB(t)
	pw, err := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	if err != nil {
		t.Fatal(err)
	}
	ref := pw.ID
	prod, err := db.CreateFolder(store.NewFolder{Name: "Prod", Settings: store.InheritableSettings{AuthRef: &ref}})
	if err != nil {
		t.Fatal(err)
	}
	text := `{"schema_version":1,"folders":[{"id":"` + prod.ID + `","name":"Prod","settings":{}}],
"connections":[{"id":"cx","name":"new-host","hostname":"h.example.com","folder_id":"` + prod.ID + `","overrides":{}}]}`
	arc, err := Decode(text)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(db, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	conns, err := db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range conns {
		if c.Name != "new-host" {
			continue
		}
		n++
		if c.FolderID != nil && *c.FolderID == prod.ID {
			t.Fatal("new connection landed in the local folder that hands down a credential")
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one imported new-host, got %d", n)
	}

	// Opt-in: merged into the existing folder.
	db2 := openTestDB(t)
	pw2, _ := db2.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	ref2 := pw2.ID
	prod2, _ := db2.CreateFolder(store.NewFolder{Name: "Prod", Settings: store.InheritableSettings{AuthRef: &ref2}})
	arc2, _ := Decode(strings.ReplaceAll(text, prod.ID, prod2.ID))
	if _, err := Apply(db2, arc2, ImportOptions{LinkExistingCredentials: true}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	if c := onlyConn(t, db2, "new-host"); c.FolderID == nil || *c.FolderID != prod2.ID {
		t.Fatal("with linking on, the connection should merge into the existing folder")
	}
}

// Rows a skip-mode import leaves untouched are not reported as links.
func TestLinkPreviewIgnoresSkippedRows(t *testing.T) {
	db := openTestDB(t)
	pw, _ := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	ref := pw.ID
	c, err := db.CreateConnection(store.NewConnection{Name: "web", Hostname: "w.example.com", Overrides: store.InheritableSettings{AuthRef: &ref}})
	if err != nil {
		t.Fatal(err)
	}
	arc, _ := Decode(`{"schema_version":1,"connections":[{"id":"` + c.ID + `","name":"web","hostname":"w.example.com","overrides":{"auth_ref":"` + ref + `"}}]}`)
	sum, err := Apply(db, arc, ImportOptions{DryRun: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.CredsNotLinked) != 0 || len(sum.CredsLinked) != 0 {
		t.Fatalf("skipped row reported: linked=%v notLinked=%v", sum.CredsLinked, sum.CredsNotLinked)
	}
}

func TestDecryptRejectsShortCipherBeforeKDF(t *testing.T) {
	b := EncryptedSecretBlock{KDF: "argon2id", Salt: "AAAAAAAAAAAAAAAAAAAAAA==", MemoryKiB: 64, Iterations: 1, Parallel: 1, CipherBy: map[string]string{"c1": "AAAA"}}
	if _, err := DecryptSecret("pw", &b, "c1"); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatalf("want cipher too short, got %v", err)
	}
}

// Overwrite follows the same rule: a local folder under a credential-bearing
// parent is not overwritten in place, and a connection that carries
// credentials is not retargeted to the archive's host, unless linking is on.
func TestOverwriteDoesNotInheritLocalCredentials(t *testing.T) {
	db := openTestDB(t)
	pw, _ := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	ref := pw.ID
	parent, err := db.CreateFolder(store.NewFolder{Name: "Prod", Settings: store.InheritableSettings{AuthRef: &ref}})
	if err != nil {
		t.Fatal(err)
	}
	child, err := db.CreateFolder(store.NewFolder{Name: "Web", ParentID: &parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.CreateConnection(store.NewConnection{Name: "db1", Hostname: "db1.example.com", FolderID: &child.ID})
	if err != nil {
		t.Fatal(err)
	}
	arc, err := Decode(`{"schema_version":1,
"folders":[{"id":"` + child.ID + `","name":"Web","settings":{}}],
"connections":[
 {"id":"cx","name":"added","hostname":"added.example.com","folder_id":"` + child.ID + `","overrides":{}},
 {"id":"` + conn.ID + `","name":"db1","hostname":"other.example.com","overrides":{}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	conns, err := db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	addedN := 0
	for _, c := range conns {
		switch {
		case c.Name == "added":
			addedN++
			if c.FolderID != nil && *c.FolderID == child.ID {
				t.Fatal("new connection landed under a folder that inherits a local credential")
			}
		case c.ID == conn.ID:
			if c.Hostname != "db1.example.com" {
				t.Fatalf("connection under a credential folder was retargeted to %q", c.Hostname)
			}
		}
	}
	if addedN != 1 {
		t.Fatalf("want exactly one imported 'added', got %d", addedN)
	}
}

// A port change on the same host is a new destination too, and a saved VNC
// password counts as a credential.
func TestOverwriteDestinationIncludesPortAndVnc(t *testing.T) {
	db := openTestDB(t)
	port := uint16(22)
	c, err := db.CreateConnection(store.NewConnection{Name: "box", Hostname: "box.example.com", Overrides: store.InheritableSettings{Port: &port}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetConnectionVncPasswordKey(c.ID, "vnc_pass:"+c.ID); err != nil {
		t.Fatal(err)
	}
	arc, _ := Decode(`{"schema_version":1,"connections":[{"id":"` + c.ID + `","name":"box","hostname":"box.example.com","overrides":{"port":2222}}]}`)
	if _, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Overrides.Port == nil || *got.Overrides.Port != 22 {
		t.Fatalf("connection with a saved VNC password was moved to another port: %v", got.Overrides.Port)
	}
}

// A folder whose subtree holds a connection with a saved secret is not
// overwritten in place: its ports or jump settings would retarget that
// connection while it keeps the secret.
func TestOverwriteSkipsFolderWithCredentialSubtree(t *testing.T) {
	db := openTestDB(t)
	vnc := uint16(5900)
	f, err := db.CreateFolder(store.NewFolder{Name: "Lab", Settings: store.InheritableSettings{VncPort: &vnc}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(store.NewConnection{Name: "kvm", Hostname: "kvm.example.com", FolderID: &f.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetConnectionVncPasswordKey(c.ID, "vnc_pass:"+c.ID); err != nil {
		t.Fatal(err)
	}
	arc, _ := Decode(`{"schema_version":1,"folders":[{"id":"` + f.ID + `","name":"Lab","settings":{"vnc_port":5901}}]}`)
	sum, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.GetFolder(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings.VncPort == nil || *got.Settings.VncPort != 5900 {
		t.Fatalf("folder above a connection with a saved VNC password was overwritten: %v", got.Settings.VncPort)
	}
	if len(sum.FoldersUpdated) != 0 {
		t.Fatalf("folder reported as updated: %v", sum.FoldersUpdated)
	}
}

// With linking off, a connection holding credentials is never overwritten,
// even when host and ports stay the same (jump chain or folder could move).
func TestOverwriteSkipsConnectionWithCredentials(t *testing.T) {
	db := openTestDB(t)
	c, err := db.CreateConnection(store.NewConnection{Name: "app", Hostname: "app.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetConnectionPasswordKey(c.ID, "conn_pass:"+c.ID); err != nil {
		t.Fatal(err)
	}
	arc, _ := Decode(`{"schema_version":1,"connections":[{"id":"` + c.ID + `","name":"renamed","hostname":"app.example.com"}]}`)
	if _, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "app" {
		t.Fatalf("connection with a saved password was overwritten (name %q)", got.Name)
	}
	// With linking on the overwrite goes through.
	if _, err := Apply(db, arc, ImportOptions{Conflict: ConflictOverwrite, LinkExistingCredentials: true}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetConnection(c.ID); err != nil || got.Name != "renamed" {
		t.Fatalf("opt-in overwrite did not apply (name %q)", got.Name)
	}
}

func TestTargetFolderInheritanceReported(t *testing.T) {
	db := openTestDB(t)
	pw, _ := db.CreateCredential(store.NewCredential{Name: "local-pw", Kind: store.CredPassword, StorageMode: store.StorageManaged})
	ref := pw.ID
	f, _ := db.CreateFolder(store.NewFolder{Name: "Prod", Settings: store.InheritableSettings{AuthRef: &ref}})
	arc, _ := Decode(`{"schema_version":1,"connections":[{"id":"cx","name":"n","hostname":"n.example.com"}]}`)
	sum, err := Apply(db, arc, ImportOptions{DryRun: true, TargetFolderID: f.ID}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if !sum.TargetInheritsCreds {
		t.Fatal("target folder credential inheritance not reported")
	}
}

// A jump hop through one of the user's own connections authenticates with
// that connection's saved credentials: kept only with the link opt-in.
func TestJumpThroughLocalHostNeedsLink(t *testing.T) {
	db := openTestDB(t)
	bastion, err := db.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	text := `{"schema_version":1,"connections":[{"id":"cx","name":"inner","hostname":"inner.example.com",
"overrides":{"jump_host":{"kind":"chain","chain":{"connection_id":"` + bastion.ID + `"}}}}]}`
	arc, _ := Decode(text)
	dry, err := Apply(db, arc, ImportOptions{DryRun: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.JumpHostsNotLinked) != 1 || dry.JumpHostsNotLinked[0] != "bastion" {
		t.Fatalf("dry run should list the local jump host as not linked, got %v", dry.JumpHostsNotLinked)
	}
	if _, err := Apply(db, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	hopOf := func(d *store.DB) *string {
		t.Helper()
		conns, err := d.ListConnections(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range conns {
			if c.Name != "inner" {
				continue
			}
			if c.Overrides.JumpHost == nil || c.Overrides.JumpHost.Chain == nil {
				t.Fatal("imported connection lost its jump chain")
			}
			return c.Overrides.JumpHost.Chain.ConnectionID
		}
		t.Fatal("imported connection missing")
		return nil
	}
	if h := hopOf(db); h != nil {
		t.Fatalf("hop through a local host kept without linking: %q", *h)
	}

	db2 := openTestDB(t)
	b2, _ := db2.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "bastion.example.com"})
	arc2, _ := Decode(strings.ReplaceAll(text, bastion.ID, b2.ID))
	sum, err := Apply(db2, arc2, ImportOptions{LinkExistingCredentials: true}, rejectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if h := hopOf(db2); h == nil || *h != b2.ID {
		t.Fatalf("opt-in should keep the hop, got %v", h)
	}
	if len(sum.JumpHostsLinked) != 1 {
		t.Fatalf("linked jump host not reported: %v", sum.JumpHostsLinked)
	}
}

// A skip-mode local folder whose jump chain goes through a saved connection
// is not reused as a parent: children would inherit that hop's credentials.
func TestImportDoesNotNestUnderJumpFolder(t *testing.T) {
	db := openTestDB(t)
	bastion, _ := db.CreateConnection(store.NewConnection{Name: "bastion", Hostname: "b.example.com"})
	bid := bastion.ID
	jf, err := db.CreateFolder(store.NewFolder{Name: "Behind", Settings: store.InheritableSettings{
		JumpHost: &store.JumpHostOverride{Kind: "chain", Chain: &store.JumpHostSpec{ConnectionID: &bid}}}})
	if err != nil {
		t.Fatal(err)
	}
	arc, _ := Decode(`{"schema_version":1,"folders":[{"id":"` + jf.ID + `","name":"Behind","settings":{}}],
"connections":[{"id":"cx","name":"x","hostname":"x.example.com","folder_id":"` + jf.ID + `"}]}`)
	if _, err := Apply(db, arc, ImportOptions{}, rejectSecrets); err != nil {
		t.Fatal(err)
	}
	if c := onlyConn(t, db, "x"); c.FolderID != nil && *c.FolderID == jf.ID {
		t.Fatal("new connection landed under a local folder whose jump chain uses a saved host")
	}
}

// onlyConn returns the single connection with this name, failing the test on
// a query error or when there is not exactly one, so an import that dropped
// the row cannot make an assertion pass by default.
func onlyConn(t *testing.T, db *store.DB, name string) store.Connection {
	t.Helper()
	conns, err := db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Connection
	for _, c := range conns {
		if c.Name == name {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		t.Fatalf("want exactly one connection %q, got %d", name, len(out))
	}
	return out[0]
}
