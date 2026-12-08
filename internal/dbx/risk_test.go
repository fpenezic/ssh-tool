package dbx

import (
	"strings"
	"testing"
)

func TestWriteRisks(t *testing.T) {
	cases := []struct{ engine, sql, want string }{
		{EnginePostgres, "DELETE FROM users", "every row"},
		{EnginePostgres, "delete from users where id = 1", "deletes rows (DELETE)"},
		{EngineMySQL, "UPDATE t SET a = 1", "every row"},
		{EngineMySQL, "UPDATE t SET a = 'where' -- where", "every row"}, // strings and comments do not count
		{EnginePostgres, "DROP TABLE audit", "drops table"},
		{EngineOracle, "TRUNCATE TABLE x", "empties"},
		{EngineMSSQL, "GRANT SELECT ON t TO bob", "permissions"},
		{EngineRedis, "FLUSHALL", "every key"},
		{EngineRedis, "DEL session:1", "deletes keys"},
		{EngineOpenSearch, "DELETE /logs-2026.01", "deletes an index"},
		{EngineRedis, `"FLUSHALL"`, "every key"},
		{EnginePostgres, "WITH x AS (SELECT 1) DELETE FROM t", "every row"},
		{EnginePostgres, "WITH old AS (SELECT id FROM t WHERE d < now()) DELETE FROM t WHERE id IN (SELECT id FROM old)", "deletes rows (DELETE)"},
		{EnginePostgres, "UPDATE t SET a = (SELECT 1 WHERE true)", "every row"},
		{EnginePostgres, "WITH x AS (DELETE FROM t RETURNING *) SELECT 1", "inside a WITH clause (DELETE)"},
		{EnginePostgres, "WITH RECURSIVE a(n) AS (SELECT 1), b AS MATERIALIZED (UPDATE t SET x = 1 RETURNING *) SELECT * FROM b", "inside a WITH clause (UPDATE)"},
		{EnginePostgres, "WITH update AS (SELECT id FROM t) DELETE FROM t", "every row"},
		{EnginePostgres, "WITH RECURSIVE r(n) AS (VALUES (1) UNION ALL SELECT n+1 FROM r WHERE n<3) SEARCH DEPTH FIRST BY n SET ord DELETE FROM t", "DELETE in a WITH statement"},
		{EnginePostgres, `WITH "x" AS (DELETE FROM t RETURNING *) SELECT * FROM "x"`, "DELETE in a WITH statement"},
		{EnginePostgres, "WITH x AS (WITH y AS (SELECT 1) DELETE FROM t RETURNING *) SELECT * FROM x", "inside a WITH clause (DELETE)"},
		{EnginePostgres, "UPDATE t SET a = (SELECT 1 WHERE true) WHERE id = 1", "changes rows (UPDATE)"},
		{EngineOpenSearch, "POST /logs/_delete_by_query\n{\"query\":{\"match_all\":{}}}", "_delete_by_query"},
	}
	for _, c := range cases {
		got := strings.Join(WriteRisks(c.engine, c.sql), " | ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s %q: %q has no %q", c.engine, c.sql, got, c.want)
		}
	}
	for _, c := range [][2]string{{EnginePostgres, "INSERT INTO t VALUES (1)"}, {EngineRedis, "SET a 1"}, {EnginePostgres, "SELECT 1"}, {EnginePostgres, "WITH x AS (SELECT 1) SELECT * FROM x"},
		{EnginePostgres, "(SELECT 1)"}, {EnginePostgres, "WITH x AS (SELECT * FROM t FOR UPDATE) SELECT * FROM x"},
		{EnginePostgres, "WITH x AS (SELECT * FROM t FOR NO KEY UPDATE) SELECT * FROM x"},
		{EnginePostgres, "WITH update AS (SELECT 1) SELECT * FROM update"}} {
		if got := WriteRisks(c[0], c[1]); len(got) != 0 {
			t.Errorf("%s %q flagged: %v", c[0], c[1], got)
		}
	}
}
