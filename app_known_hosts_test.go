package main

import (
	"strings"
	"testing"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

func TestKnownHostsForget(t *testing.T) {
	a := newAuditTestApp(t)
	for _, h := range []struct {
		host string
		port int
		fp   string
	}{{"web.example.com", 22, "SHA256:one"}, {"web.example.com", 2222, "SHA256:two"}, {"Db.example.com", 22, "SHA256:three"}} {
		if err := a.db.UpsertKnownHost(h.host, h.port, "ssh-ed25519", "AAAA", h.fp); err != nil {
			t.Fatal(err)
		}
	}
	list, err := a.KnownHostsList()
	if err != nil || len(list) != 3 {
		t.Fatalf("%+v %v", list, err)
	}
	if list[0].Hostname != "Db.example.com" || list[1].Port != 22 || list[2].Port != 2222 || list[0].AddedAt == 0 {
		t.Fatalf("order or fields: %+v", list)
	}

	// Accepted anew after the list was read: the new key stays.
	if err := a.db.UpsertKnownHost("Db.example.com", 22, "ssh-ed25519", "BBBB", "SHA256:new"); err != nil {
		t.Fatal(err)
	}
	gone, err := a.KnownHostsForget(list[:2])
	if err != nil || gone != 1 {
		t.Fatalf("gone %d, %v", gone, err)
	}
	if h, _ := a.db.GetKnownHost("web.example.com", 22); h != nil {
		t.Error("the key is still there")
	}
	if h, _ := a.db.GetKnownHost("web.example.com", 2222); h == nil {
		t.Error("the key of another port went too")
	}
	if h, _ := a.db.GetKnownHost("Db.example.com", 22); h == nil || h.Fingerprint != "SHA256:new" {
		t.Errorf("a replaced key: %+v", h)
	}
	if ev := lastAudit(t, a); ev.Action != "host_key.forget" || ev.Metadata["host"] != "web.example.com" || ev.Metadata["fingerprint"] != "SHA256:one" {
		t.Errorf("audit: %+v", ev)
	}
}

func TestRunCommandIsAudited(t *testing.T) {
	a := newAuditTestApp(t)
	user := "ops"
	hosts := []sshlayer.BatchHostInput{
		{ConnectionID: "c1", Name: "web", Hostname: "web-3", Settings: &store.ResolvedSettings{Hostname: "web.example.com", Port: 2222, Username: &user}},
		{ConnectionID: "c2", Name: "gone"}, // never dialed
	}
	a.auditBatch(hosts, "login -p hunter2-long -q hunter2; "+strings.Repeat("x", 400), []string{"hunter2", "", "hunter2-long"})
	if hosts[1].Done != nil {
		t.Error("a host without settings gets a row")
	}

	hosts[0].Done(sshlayer.BatchHostResult{State: "ok", ExitCode: 3, Stdout: "the output"})
	ev := lastAudit(t, a)
	m := ev.Metadata
	if ev.Action != "command.run" || ev.Target != "c1" || m["exit"] != "3" || m["user"] != "ops" ||
		m["host"] != "web.example.com" || m["port"] != "2222" || m["name"] != "web" || m["run_id"] == "" {
		t.Errorf("%+v", ev)
	}
	if !strings.HasPrefix(m["command"], "login -p *** -q ***; xxx") || len(m["command"]) > 303 {
		t.Errorf("command: %q", m["command"])
	}
	for k, v := range m {
		if strings.Contains(v, "output") {
			t.Errorf("the output is in %s", k)
		}
	}
}

func TestRunCommandAuditSaysWhyItFailed(t *testing.T) {
	a := newAuditTestApp(t)
	hosts := []sshlayer.BatchHostInput{{ConnectionID: "c1", Settings: &store.ResolvedSettings{}}}
	a.auditBatch(hosts, "uptime", []string{"hunter2"})
	hosts[0].Done(sshlayer.BatchHostResult{State: "error", Error: "no hunter2 here"})
	m := lastAudit(t, a).Metadata
	if _, exit := m["exit"]; exit || m["error"] != "no *** here" {
		t.Errorf("%+v", m)
	}
}

func TestRunCommandCutOffByQuitIsAudited(t *testing.T) {
	a := newAuditTestApp(t)
	set := &store.ResolvedSettings{}
	hosts := []sshlayer.BatchHostInput{{ConnectionID: "done", Settings: set}, {ConnectionID: "running", Settings: set}, {ConnectionID: "disabled", Settings: set, Refused: "disabled"}}
	a.auditBatch(hosts, "reboot", nil)
	hosts[0].Done(sshlayer.BatchHostResult{State: "ok"})
	a.auditBatchOnQuit()
	hosts[1].Done(sshlayer.BatchHostResult{State: "ok"}) // too late, one row is enough
	evs, err := a.db.ListAudit(store.AuditFilter{})
	if err != nil || len(evs) != 2 {
		t.Fatalf("%+v %v", evs, err)
	}
	if evs[0].Target != "running" || evs[0].Metadata["error"] == "" || evs[1].Target != "done" {
		t.Errorf("%+v", evs)
	}
}

func TestRunCommandAuditNamesTheCredentialsUser(t *testing.T) {
	a := newAuditTestApp(t)
	ops, none := "ops", ""
	cred, err := a.db.CreateCredential(store.NewCredential{Name: "k", Kind: "password", DefaultUsername: &ops})
	if err != nil {
		t.Fatal(err)
	}
	hosts := []sshlayer.BatchHostInput{{ConnectionID: "c1", Settings: &store.ResolvedSettings{Username: &none, AuthRef: &cred.ID}}}
	a.auditBatch(hosts, "echo "+strings.Repeat("\u754c", 400), nil)
	hosts[0].Done(sshlayer.BatchHostResult{State: "ok"})
	m := lastAudit(t, a).Metadata
	if m["user"] != "ops" || strings.Contains(m["command"], "\ufffd") || len([]rune(m["command"])) != 303 {
		t.Errorf("%+v", m)
	}
}
