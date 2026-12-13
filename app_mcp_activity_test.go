package main

import (
	"strings"
	"testing"

	"ssh-tool/internal/dbx"
)

func newActivityTestApp(t *testing.T) *App {
	t.Helper()
	a := newAuditTestApp(t)
	a.mcp = &mcpState{}
	return a
}

// The approval prompt shows the LLM's explanation and ssh-tool's risks; the
// activity entry and the audit row have to keep both, or a later look at the
// log cannot set what the LLM claimed against what ran.
func TestRecordActivityKeepsExplanationAndRisks(t *testing.T) {
	a := newActivityTestApp(t)
	a.recordActivity(McpActivity{
		SessionID: "s1", Session: "web-01", Kind: "run",
		Command: "systemctl restart nginx", Gate: "approved", Exit: "ok",
		Output:      "secret-looking output",
		Explanation: "Restarts nginx so the new config loads.",
		Risks:       []string{"stops a service", "runs as another user"},
	})

	got := a.McpActivityList("")
	if len(got) != 1 || got[0].Explanation != "Restarts nginx so the new config loads." || len(got[0].Risks) != 2 {
		t.Fatalf("activity entry = %+v", got)
	}

	ev := lastAudit(t, a)
	if ev.Action != "mcp_run" {
		t.Fatalf("action = %q", ev.Action)
	}
	if ev.Metadata["explanation"] != "Restarts nginx so the new config loads." {
		t.Errorf("explanation = %q", ev.Metadata["explanation"])
	}
	if ev.Metadata["risks"] != "stops a service; runs as another user" {
		t.Errorf("risks = %q", ev.Metadata["risks"])
	}
	// The explanation is kept with the command; the output still needs the opt-in.
	if _, ok := ev.Metadata["output"]; ok {
		t.Errorf("output persisted without mcp_audit_output")
	}
}

// A call without an explanation (read-only, auto-run) adds no empty keys.
func TestRecordActivityNoExplanationNoKeys(t *testing.T) {
	a := newActivityTestApp(t)
	a.recordActivity(McpActivity{SessionID: "s1", Session: "web-01", Kind: "run", Command: "ls", Gate: "auto", Exit: "ok"})
	ev := lastAudit(t, a)
	for _, k := range []string{"explanation", "risks"} {
		if _, ok := ev.Metadata[k]; ok {
			t.Errorf("unexpected %q key", k)
		}
	}
}

func TestRecordActivityClipsExplanation(t *testing.T) {
	a := newActivityTestApp(t)
	a.recordActivity(McpActivity{Kind: "run", Command: "x", Gate: "denied", Explanation: strings.Repeat("a", mcpExplanationMax+500)})
	got := a.McpActivityList("")[0].Explanation
	if n := len([]rune(got)); n > mcpExplanationMax+3 {
		t.Errorf("explanation not clipped: %d runes", n)
	}
}

// A statement's password is redacted in the log; the explanation must not
// carry it back in.
func TestDbActivityScrubsRedactedSecretFromExplanation(t *testing.T) {
	a := newActivityTestApp(t)
	dh := &dbHandle{info: DbHandleInfo{ID: "db1", Name: "pg", Engine: dbx.EnginePostgres}}
	sql := "CREATE USER app WITH PASSWORD 'Hunter2-secret'"
	note := approvalNote{Explanation: "Creates user app with password Hunter2-secret for the service."}
	a.mcpDbActivity(dh, sql, "CREATE ROLE", nil, "approved", note)

	e := a.McpActivityList("")[0]
	if strings.Contains(e.Command, "Hunter2-secret") {
		t.Fatalf("command not redacted: %q", e.Command)
	}
	if strings.Contains(e.Explanation, "Hunter2-secret") {
		t.Errorf("explanation still carries the secret: %q", e.Explanation)
	}
	if e.Explanation != redactedExplanationNote {
		t.Errorf("explanation = %q, want the not-kept note", e.Explanation)
	}
	if strings.Contains(lastAudit(t, a).Metadata["explanation"], "Hunter2-secret") {
		t.Errorf("audit explanation carries the secret")
	}
}

// Short and unquoted secrets (Redis AUTH, a two-character password) are
// redacted from the command; the explanation must not keep them either.
func TestScrubRedactedShortAndUnquotedSecrets(t *testing.T) {
	cases := []struct{ engine, stmt, expl string }{
		{dbx.EngineRedis, "AUTH admin s3", "Logs in as admin with password s3."},
		{dbx.EnginePostgres, "ALTER USER app PASSWORD 'pw'", "Sets app's password to pw."},
		// A password that itself contains the redaction marker.
		{dbx.EnginePostgres, "CREATE USER app WITH PASSWORD '***pw'", "Creates app with password ***pw."},
	}
	for _, c := range cases {
		red := dbx.RedactSecrets(c.engine, c.stmt)
		if red == c.stmt {
			t.Fatalf("%s: %q not redacted, test premise wrong", c.engine, c.stmt)
		}
		if got := scrubRedacted(c.expl, red); got != redactedExplanationNote {
			t.Errorf("%s: explanation kept: %q", c.engine, got)
		}
	}
}

func TestScrubRedactedLeavesPlainStatementsAlone(t *testing.T) {
	sql := "UPDATE t SET name = 'abc' WHERE id = 1"
	expl := "Renames row 1 to abc."
	if got := scrubRedacted(expl, sql); got != expl {
		t.Errorf("got %q, want unchanged", got)
	}
}
