//go:build !android && !ios

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	sshlayer "ssh-tool/internal/ssh"
	"ssh-tool/internal/store"
)

// answerMcp answers the next question with Run, after do.
func answerMcp(a *App, do func()) {
	go func() {
		for i := 0; i < 1000; i++ {
			a.mcp.approvalsMu.Lock()
			n := len(a.mcp.approvals)
			a.mcp.approvalsMu.Unlock()
			if n > 0 {
				do()
				a.mcp.approvalsMu.Lock()
				for _, ch := range a.mcp.approvals {
					ch <- mcpDecisionRun
				}
				a.mcp.approvalsMu.Unlock()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

// What the user takes back while a question is open stays taken back, also
// when the question is then answered with yes.
func TestMcpAccessTakenBackDuringQuestion(t *testing.T) {
	a, sid := mcpKafkaApp(t, false)
	v := "late"
	in := mcpKafkaProduceArgs{mcpSession: mcpSession{Session: sid}, Topic: "events", Value: &v, Explanation: "x"}
	for name, take := range map[string]func(){
		"unshared":  func() { _ = a.McpUnshareSession(sid) },
		"read only": func() { _ = a.McpShareSession(sid, "read", "") },
	} {
		if err := a.McpShareSession(sid, "read-run", ""); err != nil {
			t.Fatal(err)
		}
		answerMcp(a, take)
		if _, err := a.mcpKafkaProduce(context.Background(), in); !errors.Is(err, errAccessTaken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The manage grant and a plan.
	a.mcp.manageStore = true
	if _, err := a.planAddFolder("late", ""); err != nil {
		t.Fatal(err)
	}
	answerMcp(a, func() { _ = a.McpSetManageStore(false) })
	if _, err := a.planCommit(); !errors.Is(err, errManageOff) {
		t.Errorf("plan: %v", err)
	}
	if fs, _ := a.db.ListFolders(); len(fs) != 0 {
		t.Errorf("the plan was written: %+v", fs)
	}
}

// A mark set on a connection ends the grant of its open tab; a tab shared in
// spite of the mark stays shared.
func TestMcpMarkEndsGrant(t *testing.T) {
	a, sid := mcpKafkaApp(t, false)
	if err := a.McpShareSession(sid, "read", ""); err != nil {
		t.Fatal(err)
	}
	kc, _ := a.kafkaGet(sid)
	c, _ := a.db.GetConnection(kc.info.ConnectionID)
	on := true
	ov := c.Overrides
	ov.Sensitive = &on
	if _, err := a.updateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
		t.Fatal(err)
	}
	if g := a.McpListGrants(); len(g) != 0 {
		t.Errorf("still granted: %+v", g)
	}
	if _, err := a.mcpKafkaTopics(mcpKafkaTopicsArgs{mcpSession: mcpSession{Session: sid}}); err == nil {
		t.Error("the topics are still readable")
	}
	if err := a.McpShareSession(sid, "read", a.McpSessionMarked(sid)); err != nil {
		t.Fatal(err)
	}
	if s := a.mcpListSessions(); len(s) != 1 {
		t.Errorf("shared in spite of the mark: %+v", s)
	}
}

func TestMcpProduceShowsTheWholeRecord(t *testing.T) {
	v := strings.Repeat("a", 300) + "TAIL"
	if !strings.Contains(fullText(&v), "TAIL") {
		t.Error("the question is cut")
	}
	if s := optText(&v); strings.Contains(s, "TAIL") || !strings.Contains(s, "304 bytes") {
		t.Errorf("activity: %s", s)
	}
}

// Facts name no host the user keeps from the LLM: not in an error, nor from a
// run stored before the host went or its folder was converted.
func TestMcpFactsKeepMarkedHostsOut(t *testing.T) {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	on := true
	f, err := a.db.CreateFolder(store.NewFolder{Name: "prod", Settings: store.InheritableSettings{Sensitive: &on}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.db.CreateConnection(store.NewConnection{FolderID: &f.ID, Name: "hidden-01", Hostname: "h.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []factsGatherRequest{{Folder: "prod", Preset: "report"}, {ConnectionIDs: []string{c.ID}, Preset: "report"}} {
		if _, err := a.mcpGatherFacts(in); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v", err)
		}
	}
	if err := a.FactsSaveRun(f.ID, FactsRun{At: time.Now().UnixMilli(), Facts: []string{"kernel"}, Results: []FactsHostResult{
		{ConnectionID: "dyn:gone", Name: "hidden-02", Hostname: "192.0.2.5", State: "ok", Facts: sshlayer.HostFacts{Kernel: "k"}},
		{ConnectionID: c.ID, Name: "hidden-01", Hostname: "h.example.com", State: "ok"},
	}}); err != nil {
		t.Fatal(err)
	}
	s, err := a.mcpFactsSnapshot("prod", "")
	if err != nil || strings.Contains(s, "hidden") || strings.Contains(s, "192.0.2.5") || !strings.Contains(s, "left_out_not_in_app") {
		t.Errorf("%s, %v", s, err)
	}
}

// A finished download whose name is another's working file is not touched, and
// two at once do not share a name.
func TestMcpDownloadNamesApart(t *testing.T) {
	useTempDataDir(t)
	first, done, err := mcpDownloadDest("s", "/x/capture.part")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	done()
	second, done2, err := mcpDownloadDest("s", "/x/capture")
	if err != nil {
		t.Fatal(err)
	}
	defer done2()
	third, done3, err := mcpDownloadDest("s", "/x/capture")
	if err != nil {
		t.Fatal(err)
	}
	defer done3()
	if second+sshlayer.PartSuffix == first || second == third {
		t.Errorf("%s, %s, %s", first, second, third)
	}
}

// The mark counts whatever else is wrong with the connection, for a share and
// for a plan.
func TestMcpMarkCountsWithABrokenJump(t *testing.T) {
	a, sid := mcpKafkaApp(t, false)
	kc, _ := a.kafkaGet(sid)
	c, _ := a.db.GetConnection(kc.info.ConnectionID)
	if err := a.McpShareSession(sid, "read", ""); err != nil {
		t.Fatal(err)
	}
	on := true
	ov := c.Overrides
	ov.Sensitive, ov.JumpHost = &on, jumpConnOverride("gone")
	if _, err := a.updateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
		t.Fatal(err)
	}
	if len(a.McpListGrants()) != 0 {
		t.Error("the share goes on")
	}
	if err := a.planOffLimits(&mcpPlan{editConns: []planEditConn{{ConnID: c.ID}}}); !errors.Is(err, errSensitiveConn) {
		t.Errorf("plan: %v", err)
	}
}

// Only the user overrides a mark, and only the mark that was there.
func TestMcpOverrideOfAMark(t *testing.T) {
	a, sid := mcpKafkaApp(t, false)
	kc, _ := a.kafkaGet(sid)
	mark := func(on bool) {
		c, _ := a.db.GetConnection(kc.info.ConnectionID)
		ov := c.Overrides
		ov.Sensitive = &on
		if _, err := a.updateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
			t.Fatal(err)
		}
	}
	mark(true)
	if err := a.mcpShareOpened(sid, mcpGrantReadOnly); err == nil || a.grantLevel(sid) != mcpGrantNone {
		t.Errorf("opened by the LLM and marked meanwhile: %v", err)
	}
	if err := a.McpShareSession(sid, "read", ""); err == nil || a.grantLevel(sid) != mcpGrantNone {
		t.Errorf("marked after the app looked: %v", err)
	}
	if err := a.McpShareSession(sid, "read", a.McpSessionMarked(sid)); err != nil || a.grantLevel(sid) != mcpGrantReadOnly {
		t.Errorf("by the user: %v", err)
	}
	mark(false)
	mark(true)
	if a.grantLevel(sid) != mcpGrantNone {
		t.Error("a new mark does not end the share")
	}
	if err := a.McpShareSession(sid, "read", a.McpSessionMarked(sid)); err != nil {
		t.Fatal(err)
	}
	c, _ := a.db.GetConnection(kc.info.ConnectionID)
	ov, on := c.Overrides, true
	ov.Disabled = &on
	if _, err := a.updateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
		t.Fatal(err)
	}
	if a.grantLevel(sid) != mcpGrantNone {
		t.Error("the other mark does not end the share")
	}
}

// A call the client gave up on asks nothing any more, and nothing runs for it.
func TestMcpQuestionEndsWithTheCall(t *testing.T) {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	a.ctx = context.Background()
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan mcpDecision, 1)
	go func() { got <- a.requestApproval(ctx, "s", "s", "run", "x") }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case d := <-got:
		if d != mcpDecisionDeny {
			t.Errorf("answered %s", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the question stays open")
	}
	if len(a.mcp.approvals) != 0 {
		t.Error("the question is still listed")
	}
	if _, err := sshlayer.RunCapture(ctx, new(gossh.Client), "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("run: %v", err)
	}
}

// A quick connect counts with the folder it was opened in.
func TestMcpMarkOfAQuickConnect(t *testing.T) {
	a := oneShotTestApp(t)
	f, err := a.db.CreateFolder(store.NewFolder{Name: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	a.quick.put(store.Connection{ID: "quick:x", FolderID: &f.ID})
	a.sessionMeta["s"] = sessionMetaEntry{connectionID: "quick:x"}
	if a.sessionMarked("s") != 0 {
		t.Error("marked before")
	}
	on := true
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &store.InheritableSettings{Sensitive: &on}}); err != nil {
		t.Fatal(err)
	}
	if a.sessionMarked("s") == 0 {
		t.Error("the folder's mark does not count")
	}
}

// A run gathered on another machine names inventory hosts by ids of its own:
// they are found by name and address, and judged by the host that is here.
func TestMcpFactsOfAnotherMachine(t *testing.T) {
	a := newResolveTestApp(t)
	a.mcp = newMcpState()
	f, err := a.db.CreateFolder(store.NewFolder{Name: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "hetzner"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{
		{ID: "here-1", ExternalID: "1", Name: "web-1", Hostname: "192.0.2.1"},
		{ID: "here-2", ExternalID: "2", Name: "web-2", Hostname: "192.0.2.2"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.SetDynamicEntryDisabled(f.ID, "2", true); err != nil {
		t.Fatal(err)
	}
	if err := a.FactsSaveRun(f.ID, FactsRun{At: time.Now().UnixMilli(), Facts: []string{"kernel"}, Results: []FactsHostResult{
		{ConnectionID: "dyn:there-1", Name: "web-1", Hostname: "192.0.2.1", State: "ok"},
		{ConnectionID: "dyn:there-2", Name: "web-2", Hostname: "192.0.2.2", State: "ok"},
		{ConnectionID: "dyn:there-3", Name: "web-3", Hostname: "192.0.2.3", State: "ok"},
	}}); err != nil {
		t.Fatal(err)
	}
	// The same name and address in another folder is another host.
	other, err := a.db.CreateFolder(store.NewFolder{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: other.ID, Provider: "hetzner"}); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(other.ID, []store.DynamicEntry{
		{ID: "other-3", ExternalID: "3", Name: "web-3", Hostname: "192.0.2.3"},
	}); err != nil {
		t.Fatal(err)
	}
	s, err := a.mcpFactsSnapshot("cloud", "")
	if err != nil || !strings.Contains(s, "dyn:here-1") || strings.Contains(s, "web-2") || strings.Contains(s, "web-3") {
		t.Errorf("%s, %v", s, err)
	}
}

// A session of an inventory host whose cached row is gone goes by what stands
// for the host now.
func TestMcpMarkOfAGoneHost(t *testing.T) {
	a := oneShotTestApp(t)
	f, err := a.db.CreateFolder(store.NewFolder{Name: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.CreateDynamicFolder(store.DynamicFolder{FolderID: f.ID, Provider: "hetzner"}); err != nil {
		t.Fatal(err)
	}
	var rows []store.DynamicEntry
	for _, n := range []string{"pinned", "linked", "back", "gone", "unpinned"} {
		rows = append(rows, store.DynamicEntry{ID: n, ExternalID: "x-" + n, Name: n, Hostname: n + ".example.com"})
		a.sessionMeta[n] = sessionMetaEntry{connectionID: "dyn:" + n}
	}
	if err := a.db.ReplaceDynamicEntries(f.ID, rows); err != nil {
		t.Fatal(err)
	}
	want := func(what string, marks map[string]mcpMarks) {
		t.Helper()
		for _, r := range rows {
			if m := a.sessionMarked(r.ID); m != marks[r.ID] {
				t.Errorf("%s, %s: %q", what, r.ID, m)
			}
		}
	}
	want("listed", nil)
	pinned, err := a.PinDynamicEntry(PinDynamicEntryInput{EntryID: "pinned", FolderID: f.ID})
	if err != nil {
		t.Fatal(err)
	}
	brief, err := a.PinDynamicEntry(PinDynamicEntryInput{EntryID: "unpinned", FolderID: f.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.ConnectionsDelete(brief.ID); err != nil {
		t.Fatal(err)
	}
	linked, err := a.db.CreateConnection(store.NewConnection{Name: "linked", Hostname: "linked.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DynamicEntryLink(f.ID, "linked", linked.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: "back-2", ExternalID: "x-back", Name: "back", Hostname: "back.example.com"}}); err != nil {
		t.Fatal(err)
	}
	want("gone", nil)
	on := true
	for _, c := range []*store.Connection{pinned, linked} {
		ov := c.Overrides
		ov.Sensitive = &on
		if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &ov}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.DynamicEntrySetDisabled("back-2", true); err != nil {
		t.Fatal(err)
	}
	want("marked", map[string]mcpMarks{"pinned": markSensitive, "linked": markSensitive, "back": markDisabled})
	// A refresh that read the links before does not put the linked host's row back.
	if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{
		{ID: "linked", ExternalID: "x-linked", Name: "linked", Hostname: "linked.example.com"},
		{ID: "back-2", ExternalID: "x-back", Name: "back", Hostname: "back.example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	if e, err := a.db.GetDynamicEntry("linked"); err != nil || e != nil {
		t.Errorf("the linked host is listed again: %v %v", e, err)
	}
	want("late refresh", map[string]mcpMarks{"pinned": markSensitive, "linked": markSensitive, "back": markDisabled})
	// A refresh that misses the hosts takes the link and the disabled mark away;
	// for the open sessions they count.
	if err := a.db.ReplaceAndPruneIf(f.ID, nil, []string{}, ""); err != nil {
		t.Fatal(err)
	}
	if l, err := a.db.GetDynamicEntryLink(f.ID, "x-linked"); err != nil || l != nil {
		t.Fatalf("the link is still there: %v %v", l, err)
	}
	want("missed", map[string]mcpMarks{"pinned": markSensitive, "linked": markSensitive, "back": markDisabled})
	if err := a.db.ReplaceDynamicEntries(f.ID, []store.DynamicEntry{{ID: "back-3", ExternalID: "x-back", Name: "back", Hostname: "back.example.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &store.InheritableSettings{Sensitive: &on}}); err != nil {
		t.Fatal(err)
	}
	if m := a.sessionMarked("gone"); m != markSensitive {
		t.Errorf("its folder marked: %q", m)
	}
	off := false
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &store.InheritableSettings{Sensitive: &off}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConvertDynamicFolderToStatic(f.ID); err != nil {
		t.Fatal(err)
	}
	if m := a.sessionMarked("pinned"); m != markSensitive {
		t.Errorf("pinned, folder converted: %q", m)
	}
	conns, err := a.db.ListConnections(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conns {
		if c.Name != "back" {
			continue
		}
		c.Overrides.Sensitive, c.Overrides.Disabled = &on, &off
		if _, err := a.db.UpdateConnection(store.UpdateConnection{ID: c.ID, Overrides: &c.Overrides}); err != nil {
			t.Fatal(err)
		}
	}
	if m := a.sessionMarked("back"); m != markSensitive {
		t.Errorf("converted: %q", m)
	}
	// The connection stands alone now, whatever its old folder says.
	if _, err := a.db.UpdateFolder(store.UpdateFolder{ID: f.ID, Settings: &store.InheritableSettings{Disabled: &on}}); err != nil {
		t.Fatal(err)
	}
	if m := a.sessionMarked("back"); m != markSensitive {
		t.Errorf("converted, folder disabled: %q", m)
	}
	for _, c := range conns {
		if c.Name == "back" {
			if err := a.db.DeleteConnection(c.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if m := a.sessionMarked("back"); m != allMarks {
		t.Errorf("its connection deleted: %q", m)
	}
	if err := a.db.DeleteFolder(f.ID); err != nil {
		t.Fatal(err)
	}
	if m := a.sessionMarked("gone"); m == 0 {
		t.Error("nothing left of the host, and no question")
	}
	if err := a.db.DeleteConnection(linked.ID); err != nil {
		t.Fatal(err)
	}
	a.sessionMeta["saved"] = sessionMetaEntry{connectionID: linked.ID}
	if m := a.sessionMarked("saved"); m == 0 || a.offLimits(linked.ID) {
		t.Errorf("a deleted connection: %q, off limits %v", m, a.offLimits(linked.ID))
	}
}
