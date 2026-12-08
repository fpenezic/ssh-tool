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
		code := codeOnly(engine, st.Text)
		if w[0] != "WITH" {
			add(sqlRisk(topLevelWords(engine, code)))
			continue
		}
		// WITH: parsed where it is plain, otherwise (quoted names, SEARCH /
		// CYCLE, a WITH nested in a body, anything unusual) a conservative
		// scan of the whole statement. Over-flagging is the safe side.
		bodies, main, ok := cteParts(code)
		mw := topLevelWords(engine, main)
		if !ok || len(mw) == 0 || !sqlVerb[mw[0]] {
			if x := dmlWord(leadWords(engine, code, -1)); x != "" {
				add("may change data (" + x + " in a WITH statement)")
			}
			continue
		}
		for _, b := range bodies {
			// PostgreSQL runs a DELETE / UPDATE / INSERT / MERGE inside a
			// CTE even when the statement it leads to only reads.
			bw := leadWords(engine, b, -1)
			if len(bw) == 0 {
				continue
			}
			x := ""
			switch bw[0] {
			case "DELETE", "UPDATE", "INSERT", "MERGE":
				x = bw[0]
			case "WITH":
				x = dmlWord(bw)
			}
			if x != "" {
				add("changes data inside a WITH clause (" + x + ")")
			}
		}
		add(sqlRisk(mw))
	}
	return out
}

// topLevelWords is the words of code (already codeOnly) outside any
// brackets, upper-cased: a subquery's WHERE does not filter the outer
// UPDATE or DELETE.
func topLevelWords(engine, code string) []string {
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
	return leadWords(engine, b.String(), -1)
}

// sqlVerb: words a statement can start with after its CTEs.
var sqlVerb = map[string]bool{"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "VALUES": true, "TABLE": true}

// dmlWord returns the first data-changing keyword in w, "" when none. FOR
// [NO KEY] UPDATE locks rows and does not count. An identifier spelled like
// a keyword can be flagged: this is the conservative fallback.
func dmlWord(w []string) string {
	for i, x := range w {
		switch x {
		case "DELETE", "INSERT", "MERGE", "TRUNCATE", "DROP":
			return x
		case "UPDATE":
			if i > 0 && (w[i-1] == "FOR" || w[i-1] == "KEY") {
				continue
			}
			return x
		}
	}
	return ""
}

// cteParts splits WITH [RECURSIVE] name [(cols)] AS [[NOT] MATERIALIZED]
// (body) [, ...] main into the CTE bodies and the main statement, on code
// that is already codeOnly. ok is false for anything that does not start
// with WITH or does not parse that way. A CTE named like a keyword (update)
// is a name here, not a verb.
func cteParts(code string) (bodies []string, main string, ok bool) {
	i := skipSpace(code, 0)
	w, i := wordAt(code, i)
	if !strings.EqualFold(w, "WITH") {
		return nil, "", false
	}
	if w2, j := wordAt(code, skipSpace(code, i)); strings.EqualFold(w2, "RECURSIVE") {
		i = j
	}
	for {
		// The name, then an optional column list.
		i = skipSpace(code, i)
		if _, j := wordAt(code, i); j == i {
			return nil, "", false
		} else {
			i = j
		}
		i = skipSpace(code, i)
		if i < len(code) && code[i] == '(' {
			end := closeParen(code, i)
			if end < 0 {
				return nil, "", false
			}
			i = skipSpace(code, end+1)
		}
		w, j := wordAt(code, i)
		if !strings.EqualFold(w, "AS") {
			return nil, "", false
		}
		i = skipSpace(code, j)
		for {
			w, j := wordAt(code, i)
			if strings.EqualFold(w, "NOT") || strings.EqualFold(w, "MATERIALIZED") {
				i = skipSpace(code, j)
				continue
			}
			break
		}
		if i >= len(code) || code[i] != '(' {
			return nil, "", false
		}
		end := closeParen(code, i)
		if end < 0 {
			return nil, "", false
		}
		bodies = append(bodies, code[i+1:end])
		i = skipSpace(code, end+1)
		if i < len(code) && code[i] == ',' {
			i++
			continue
		}
		return bodies, code[i:], true
	}
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// wordAt returns the identifier starting at i and the index after it.
func wordAt(s string, i int) (string, int) {
	j := i
	for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9') {
		j++
	}
	return s[i:j], j
}

// closeParen returns the index of the bracket closing the one at open.
func closeParen(s string, open int) int {
	depth := 0
	for k := open; k < len(s); k++ {
		switch s[k] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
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
	if len(w) == 0 {
		return ""
	}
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
