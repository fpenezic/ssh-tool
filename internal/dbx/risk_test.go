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
		{EngineOpenSearch, "POST /logs/_delete_by_query\n{\"query\":{\"match_all\":{}}}", "_delete_by_query"},
	}
	for _, c := range cases {
		got := strings.Join(WriteRisks(c.engine, c.sql), " | ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s %q: %q has no %q", c.engine, c.sql, got, c.want)
		}
	}
	for _, c := range [][2]string{{EnginePostgres, "INSERT INTO t VALUES (1)"}, {EngineRedis, "SET a 1"}, {EnginePostgres, "SELECT 1"}} {
		if got := WriteRisks(c[0], c[1]); len(got) != 0 {
			t.Errorf("%s %q flagged: %v", c[0], c[1], got)
		}
	}
}
