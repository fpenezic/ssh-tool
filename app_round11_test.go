package main

import (
	"context"
	"strings"
	"testing"

	"ssh-tool/internal/store"
)

// A mark set after the tab was opened counts, on the connection and on its folder.
func TestSessionSensitiveIsReadNow(t *testing.T) {
	a := newDbTestApp(t)
	f, err := a.db.CreateFolder(store.NewFolder{Name: "production"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.db.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "x", Hostname: "x.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	a.dbHandles = map[string]*dbHandle{"db:1": {info: DbHandleInfo{ID: "db:1", ConnectionID: c.ID}}}
	a.kafkaClusters = map[string]*kafkaCluster{"kafka:1": {info: KafkaClusterInfo{ID: "kafka:1", ConnectionID: c.ID}}}
	if a.SessionSensitive("db:1") || a.SessionSensitive("kafka:1") {
		t.Error("not marked yet")
	}
	yes := true
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &store.InheritableSettings{Sensitive: &yes}}); err != nil {
		t.Fatal(err)
	}
	if !a.SessionSensitive("db:1") || !a.SessionSensitive("kafka:1") {
		t.Error("the mark on the folder does not reach the open tab")
	}
	if !a.SessionSensitive("gone") {
		t.Error("a tab nobody knows is not asked about")
	}
	a.dbHandles["db:1"].info.Sensitive = true
	if err := a.db.DeleteConnection(c.ID); err != nil {
		t.Fatal(err)
	}
	if !a.SessionSensitive("db:1") {
		t.Error("the mark from before is lost with the connection")
	}
}

// Redis takes a password without a user, other databases do not.
func TestDbLoginWithoutAUser(t *testing.T) {
	a := newDbTestApp(t)
	cred := dbTestCred(t, a, "", "pw")
	for engine, ok := range map[string]bool{"redis": true, "postgres": false} {
		u, p, err := a.dbLogin(context.Background(), &store.ResolvedSettings{DbEngine: engine, DbCredentialRef: &cred})
		if ok && (err != nil || u != "" || p != "pw") || !ok && (err == nil || !strings.Contains(err.Error(), "no username")) {
			t.Errorf("%s: %q %q %v", engine, u, p, err)
		}
	}
}
