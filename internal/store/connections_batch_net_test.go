package store

import (
	"path/filepath"
	"testing"
)

func TestBatchNetworkProfile(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := db.CreateConnection(NewConnection{Name: "a", Hostname: "a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	vpn, direct := "vpn", ""
	for _, step := range []struct {
		p    BatchOverridePatch
		want *string
	}{
		{BatchOverridePatch{Patch: InheritableSettings{NetworkProfileID: &vpn}}, &vpn},
		{BatchOverridePatch{Patch: InheritableSettings{NetworkProfileID: &direct}}, &direct},
		{BatchOverridePatch{}, &direct},
		{BatchOverridePatch{ClearFields: []string{"network_profile_id"}}, nil},
	} {
		if _, err := db.BatchUpdateConnectionOverrides([]string{c.ID}, step.p); err != nil {
			t.Fatal(err)
		}
		got, _ := db.GetConnection(c.ID)
		if n := got.Overrides.NetworkProfileID; (n == nil) != (step.want == nil) || n != nil && *n != *step.want {
			t.Errorf("%+v: network profile %v", step.p, n)
		}
	}
}
