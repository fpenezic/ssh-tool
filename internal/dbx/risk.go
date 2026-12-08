package dbx

import "strings"

// WriteRisks lists, in plain words, what a script for engine does that a
// reviewer should know before approving it: dropping or emptying tables,
// changing every row, changing schema or permissions, deleting keys. Shown in
// the approval prompt next to the LLM's explanation, computed independently
// of it. Strings and comments do not count (codeOnly). A heuristic: it may
// flag more than the script does.
func WriteRisks(engine, script string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, st := range Split(engine, script) {
		w := leadWords(engine, st.Text, -1)
		if len(w) == 0 {
			continue
		}
		switch engine {
		case EngineRedis:
			add(redisRisk(w))
			continue
		case EngineOpenSearch:
			add(osRisk(st.Text, w))
			continue
		}
		add(sqlRisk(w))
	}
	return out
}

func has(words []string, w string) bool {
	for _, x := range words {
		if x == w {
			return true
		}
	}
	return false
}

func sqlRisk(w []string) string {
	switch w[0] {
	case "DROP":
		return "drops " + strings.ToLower(second(w)) + " (DROP)"
	case "TRUNCATE":
		return "empties a table (TRUNCATE)"
	case "DELETE":
		if !has(w, "WHERE") {
			return "deletes every row of the table (DELETE without WHERE)"
		}
		return "deletes rows (DELETE)"
	case "UPDATE":
		if !has(w, "WHERE") {
			return "changes every row of the table (UPDATE without WHERE)"
		}
		return "changes rows (UPDATE)"
	case "ALTER", "RENAME":
		return "changes the schema (" + w[0] + ")"
	case "GRANT", "REVOKE":
		return "changes permissions (" + w[0] + ")"
	case "CREATE":
		if has(w, "USER") || has(w, "ROLE") || has(w, "LOGIN") {
			return "creates a user or role"
		}
	case "INSERT", "MERGE", "REPLACE", "UPSERT":
		return ""
	}
	return ""
}

func second(w []string) string {
	if len(w) > 1 {
		return w[1]
	}
	return "an object"
}

func redisRisk(w []string) string {
	switch w[0] {
	case "FLUSHALL", "FLUSHDB":
		return "deletes every key (" + w[0] + ")"
	case "DEL", "UNLINK", "HDEL", "SREM", "ZREM", "LREM", "XDEL", "GETDEL":
		return "deletes keys or members (" + w[0] + ")"
	case "CONFIG", "ACL", "SHUTDOWN", "DEBUG", "SCRIPT", "FUNCTION", "MODULE", "SLAVEOF", "REPLICAOF", "FAILOVER":
		return "changes the server (" + w[0] + ")"
	case "EXPIRE", "PEXPIRE", "EXPIREAT", "PEXPIREAT", "RENAME", "RENAMENX", "MOVE":
		return "renames, moves or expires keys (" + w[0] + ")"
	}
	return ""
}

func osRisk(text string, w []string) string {
	switch w[0] {
	case "DELETE":
		return "deletes an index or documents (DELETE request)"
	}
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "_delete_by_query"):
		return "deletes documents by query (_delete_by_query)"
	case strings.Contains(low, "_update_by_query"):
		return "changes documents by query (_update_by_query)"
	case strings.Contains(low, "_close") || strings.Contains(low, "_shrink") || strings.Contains(low, "_split") || strings.Contains(low, "_rollover"):
		return "changes an index (close / shrink / split / rollover)"
	case w[0] == "PUT" && strings.Contains(low, "_settings"):
		return "changes index or cluster settings"
	}
	return ""
}
