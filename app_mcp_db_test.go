//go:build !android && !ios

package main

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	"ssh-tool/internal/dbx"
	"ssh-tool/internal/store"
)

// mcpDbApp opens a Database tab, direct transport, on the server in
// DBTEST_PG (see internal/dbx/integration_test.go), not shared yet.
func mcpDbApp(t *testing.T, readOnly bool) (*App, string) {
	t.Helper()
	return mcpDbAppOn(t, "DBTEST_PG", dbx.EnginePostgres, readOnly)
}

func mcpDbAppOn(t *testing.T, env, engine string, readOnly bool) (*App, string) {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	a := newDbTestApp(t)
	a.mcp = newMcpState()
	a.ctx = context.Background()
	cred := dbTestCred(t, a, u.User.Username(), pw)
	on, off := true, false
	addr, name := u.Host, strings.TrimPrefix(u.Path, "/")
	c, err := a.db.CreateConnection(store.NewConnection{Name: "pg", Hostname: "pg.example.com", Overrides: store.InheritableSettings{
		DbEnabled: &on, DbEngine: &engine, DbAddr: &addr, DbName: &name, DbUseTunnel: &off,
		DbCredentialRef: &cred, DbReadOnly: &readOnly,
	}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := a.DbOpen(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.DbClose(info.ID) })
	return a, info.ID
}

func TestMcpDbNeedsShare(t *testing.T) {
	a, sid := mcpDbApp(t, false)
	if _, err := a.mcpDbQuery(context.Background(), mcpDbQueryArgs{mcpSession: mcpSession{Session: sid}, SQL: "SELECT 1"}); err == nil {
		t.Fatal("unshared Database session readable")
	}
	if err := a.McpShareSession(sid, "read", ""); err != nil {
		t.Fatal(err)
	}
	g := a.McpListGrants()
	if len(g) != 1 || g[0].Kind != "db" || !strings.HasSuffix(g[0].Name, "(Database)") {
		t.Fatalf("grants = %+v", g)
	}
	a.DbClose(sid)
	if g := a.McpListGrants(); len(g) != 0 {
		t.Fatalf("grant outlived its tab: %+v", g)
	}
}

// db_query is read-only on a writable connection too; db_execute needs
// read-run, refuses transaction control, and runs.
func TestMcpDbQueryAndExecute(t *testing.T) {
	a, sid := mcpDbApp(t, false)
	if err := a.McpShareSession(sid, "read", ""); err != nil {
		t.Fatal(err)
	}
	out, err := a.mcpDbQuery(context.Background(), mcpDbQueryArgs{mcpSession: mcpSession{Session: sid}, SQL: "SELECT 1 AS one, NULL AS nothing, 'a\tb' AS tab; DELETE FROM pg_class"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "one\tnothing\ttab\n1\tNULL\ta\\tb\n(1 row)") || !strings.Contains(out, "read-only connection: delete") {
		t.Fatalf("query output:\n%s", out)
	}
	// A write a keyword check cannot see is the server's to refuse.
	out, _ = a.mcpDbQuery(context.Background(), mcpDbQueryArgs{mcpSession: mcpSession{Session: sid}, SQL: "CREATE TEMP SEQUENCE s; SELECT nextval('s')"})
	if !strings.Contains(out, "read-only connection: create") {
		t.Fatalf("create in db_query:\n%s", out)
	}
	if _, err := a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: "CREATE TEMP TABLE t (a int)"}); err == nil || !strings.Contains(err.Error(), "read-run") {
		t.Fatalf("execute on a read share: %v", err)
	}
	if err := a.McpShareSession(sid, "read-run-yolo", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: "BEGIN; CREATE TEMP TABLE t (a int)"}); err == nil || !strings.Contains(err.Error(), "transaction control") {
		t.Fatalf("BEGIN in db_execute: %v", err)
	}
	out, err = a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: "CREATE TEMP TABLE mcp_t (a int); INSERT INTO mcp_t VALUES (1), (2)"})
	if err != nil || !strings.Contains(out, "INSERT 0 2") {
		t.Fatalf("execute: %q %v", out, err)
	}
	// A session per call: what one leaves in it does not reach the next.
	for _, sql := range []string{"SELECT count(*) FROM mcp_t", "SHOW search_path"} {
		set, err := a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: "SET search_path = elsewhere; SHOW search_path"})
		if err != nil || !strings.Contains(set, "elsewhere") {
			t.Fatalf("set: %q %v", set, err)
		}
		out, err = a.mcpDbQuery(context.Background(), mcpDbQueryArgs{mcpSession: mcpSession{Session: sid}, SQL: sql})
		if err != nil || strings.Contains(out, "elsewhere") || !strings.Contains(out, map[bool]string{true: "public", false: `"mcp_t" does not exist`}[strings.HasPrefix(sql, "SHOW")]) {
			t.Fatalf("%s after execute: %q %v", sql, out, err)
		}
	}
}

func TestMcpDbExecuteReadOnlyConnection(t *testing.T) {
	a, sid := mcpDbApp(t, true)
	if err := a.McpShareSession(sid, "read-run-yolo", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: "CREATE TEMP TABLE t (a int)"}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("execute on a read-only connection: %v", err)
	}
}

func TestFormatDbResultsBudget(t *testing.T) {
	v := strings.Repeat("x", 100)
	r := &dbx.Result{Statement: "SELECT", HasRows: true, Columns: []dbx.ResultColumn{{Name: "c"}}}
	for i := 0; i < 50; i++ {
		r.Rows = append(r.Rows, []*string{&v})
	}
	out := formatDbResults([]*dbx.Result{r}, 1000)
	if len(out) > 1200 || !strings.Contains(out, "more exist") || !strings.Contains(out, "cut at the byte budget") {
		t.Fatalf("budget not kept (%d bytes):\n%s", len(out), out)
	}
}

// A procedure that leaves a transaction open: what it wrote is lost with the
// session of the call, and the answer says so.
func TestMcpDbExecuteOpenTransaction(t *testing.T) {
	a, sid := mcpDbAppOn(t, "DBTEST_MYSQL", dbx.EngineMySQL, false)
	if err := a.McpShareSession(sid, "read-run-yolo", ""); err != nil {
		t.Fatal(err)
	}
	run := func(sql string) string {
		t.Helper()
		out, err := a.mcpDbExecute(context.Background(), mcpDbExecuteArgs{mcpSession: mcpSession{Session: sid}, SQL: sql})
		if err != nil || strings.Contains(out, "error: ") {
			t.Fatalf("%s: %q %v", sql, out, err)
		}
		return out
	}
	run("DROP PROCEDURE IF EXISTS mcp_open; DROP TABLE IF EXISTS mcp_open_t; CREATE TABLE mcp_open_t (a int)")
	defer run("DROP PROCEDURE IF EXISTS mcp_open; DROP TABLE mcp_open_t")
	u, _ := url.Parse(os.Getenv("DBTEST_MYSQL"))
	pw, _ := u.User.Password()
	direct, err := sql.Open("mysql", u.User.Username()+":"+pw+"@tcp("+u.Host+")"+u.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if _, err := direct.Exec("CREATE PROCEDURE mcp_open() BEGIN START TRANSACTION; INSERT INTO mcp_open_t VALUES (1); END"); err != nil {
		t.Fatal(err)
	}
	if out := run("INSERT INTO mcp_open_t VALUES (2)"); strings.Contains(out, "WARNING") {
		t.Errorf("a plain insert: %q", out)
	}
	if out := run("CALL mcp_open()"); !strings.Contains(out, "left a transaction open") {
		t.Errorf("no warning: %q", out)
	}
}
