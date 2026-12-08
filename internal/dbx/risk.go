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
		if engine == EngineRedis {
			// Decoded the way the client sends it: a quoted "FLUSHALL" is
			// the command, not a string to ignore.
			if args, err := rdArgs(st.Text); err == nil && len(args) > 0 {
				w := make([]string, len(args))
				for i, a := range args {
					w[i] = strings.ToUpper(a)
				}
				add(redisRisk(w))
			}
			continue
		}
		w := leadWords(engine, st.Text, -1)
		if len(w) == 0 {
			continue
		}
		if engine == EngineOpenSearch {
			add(osRisk(st.Text, w))
			continue
		}
		add(sqlRisk(topLevelWords(engine, st.Text)))
		if w[0] == "WITH" {
			// PostgreSQL runs a DELETE / UPDATE / INSERT inside a CTE even
			// when the statement it leads to only reads.
			for _, x := range w[1:] {
				if x == "DELETE" || x == "UPDATE" || x == "INSERT" || x == "MERGE" {
					add("changes data inside a WITH clause (" + x + ")")
					break
				}
			}
		}
	}
	return out
}

// topLevelWords is a statement's words outside any brackets, upper-cased:
// a subquery's WHERE does not filter the outer UPDATE, and the statement a
// CTE (WITH ... AS (...)) leads to is the one that runs. Strings and
// comments are blanked first (codeOnly).
func topLevelWords(engine, stmt string) []string {
	code := codeOnly(engine, stmt)
	var b strings.Builder
	depth := 0
	for i := 0; i < len(code); i++ {
		switch c := code[i]; {
		case c == '(':
			depth++
			b.WriteByte(' ')
		case c == ')':
			if depth > 0 {
				depth--
			}
			b.WriteByte(' ')
		case depth == 0:
			b.WriteByte(c)
		default:
			b.WriteByte(' ')
		}
	}
	w := leadWords(engine, b.String(), -1)
	// WITH name AS (...) [, name AS (...)] <statement>: skip to the verb.
	if len(w) > 0 && w[0] == "WITH" {
		for i, x := range w {
			switch x {
			case "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "VALUES", "TABLE":
				return w[i:]
			}
		}
	}
	return w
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
