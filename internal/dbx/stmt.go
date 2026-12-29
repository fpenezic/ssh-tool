package dbx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Stmt is one statement of a script: its text (no trailing semicolon) and
// its byte range in the script, so the editor can find the statement under
// the cursor.
type Stmt struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// Split cuts a script into statements on top-level semicolons. Quotes,
// quoted identifiers, comments and (Postgres) dollar-quoted bodies are
// skipped, so a semicolon inside a function body or a string does not
// split. Empty statements (only whitespace / comments) are dropped. MySQL's
// DELIMITER client command is not supported: a stored routine body has to
// go in as one statement on its own.
//
// Oracle and SQL Server also end a statement at a line holding only "/"
// (SQL*Plus) or GO (sqlcmd), and a block - PL/SQL, a stored routine, a
// T-SQL DECLARE / BEGIN / IF batch - runs to that line or the end of the
// script, semicolons and all (see blockStmt).
func Split(engine, script string) []Stmt {
	switch engine {
	case EngineOpenSearch:
		return osSplit(script)
	case EngineRedis:
		return rdSplit(script)
	}
	var out []Stmt
	start := 0
	emit := func(end int) {
		text := strings.TrimSpace(script[start:end])
		if text != "" && leadKeyword(engine, text) != "" {
			off := start + strings.Index(script[start:end], text)
			out = append(out, Stmt{Text: text, Start: off, End: off + len(text)})
		}
	}
	blockFrom, block := -1, false
	batch := 0 // where the statements since the last GO start in out
	skip := newSkipper(engine, script)
	for i := 0; i < len(script); {
		if i == 0 || script[i-1] == '\n' {
			if n, count, ok := terminatorLine(engine, script, i); ok && goFits(len(out)+pending(engine, script[start:i]), len(out)-batch+pending(engine, script[start:i]), count) {
				emit(i)
				// GO n runs the batch n times, as sqlcmd does.
				one := out[batch:]
				for k := 1; k < count; k++ {
					out = append(out, one...)
				}
				start, i, batch = n, n, len(out)
				continue
			}
		}
		if n := skip.next(i); n > i {
			i = n
			continue
		}
		if script[i] == ';' {
			if blockFrom != start {
				blockFrom, block = start, blockStmt(engine, script[start:i])
			}
			if !block {
				emit(i)
				start = i + 1
			}
		}
		i++
	}
	emit(len(script))
	return out
}

// maxGoStatements bounds the whole script once GO's repeat counts are
// expanded: each batch is copied that many times into the statement list.
// A count that would go past it is not cut short: the line is then no
// separator, and the server refuses the GO in the batch.
const maxGoStatements = 100000

// goFits: the list holds total statements once the one before the GO line
// is in, the last batch of them; repeating it count times stays within the
// bound. Divided,
// not multiplied, so nothing overflows on 32-bit.
func goFits(total, batch, count int) bool {
	if count <= 1 || batch == 0 {
		return true
	}
	return total <= maxGoStatements && batch <= (maxGoStatements-total)/(count-1)
}

// pending is 1 when text still holds a statement to emit.
func pending(engine, text string) int {
	if t := strings.TrimSpace(text); t != "" && leadKeyword(engine, t) != "" {
		return 1
	}
	return 0
}

// terminatorLine reports a line at i that ends a statement or batch: "/"
// on Oracle, "@" (the db2 -td@ convention) or "/" on Db2, GO on SQL
// Server, which may carry a repeat count (count, at least 1) and a --
// comment. n is where the next line starts.
func terminatorLine(engine, s string, i int) (n, count int, ok bool) {
	if engine != EngineOracle && engine != EngineMSSQL && engine != EngineDB2 {
		return i, 0, false
	}
	n = lineEnd(s, i)
	line := strings.TrimSpace(s[i:n])
	if engine == EngineOracle {
		return n, 1, line == "/"
	}
	if engine == EngineDB2 {
		return n, 1, line == "@" || line == "/"
	}
	if j := strings.Index(line, "--"); j >= 0 {
		line = line[:j]
	}
	f := strings.Fields(line)
	if len(f) == 0 || len(f) > 2 || !strings.EqualFold(f[0], "GO") {
		return n, 0, false
	}
	count = 1
	if len(f) == 2 {
		c, err := strconv.Atoi(f[1])
		if err != nil || c < 1 || c > maxGoStatements {
			return n, 0, false
		}
		count = c
	}
	return n, count, true
}

// blockStmt reports a statement whose own semicolons do not end it: a
// PL/SQL block, stored unit or WITH FUNCTION query on Oracle; on SQL Server a routine or
// trigger body, a BEGIN ... END block, an IF / WHILE, and a DECLARE (its
// variables live as long as the batch, so what follows has to go with
// it). stmt is the statement so far, from its start.
func blockStmt(engine, stmt string) bool {
	w := leadWords(engine, stmt, 5)
	at := func(i int) string {
		if i < len(w) {
			return w[i]
		}
		return ""
	}
	switch engine {
	case EngineOracle:
		switch at(0) {
		case "DECLARE", "BEGIN":
			return true
		case "WITH":
			// WITH FUNCTION / PROCEDURE: PL/SQL in a query, ended by "/"
			// like any block (SQL*Plus does the same).
			return at(1) == "FUNCTION" || at(1) == "PROCEDURE"
		case "CREATE":
			i := 1
			if at(i) == "OR" && at(i+1) == "REPLACE" {
				i += 2
			}
			if at(i) == "EDITIONABLE" || at(i) == "NONEDITIONABLE" {
				i++
			}
			switch at(i) {
			case "PROCEDURE", "FUNCTION", "PACKAGE", "TRIGGER", "TYPE":
				return true
			}
		}
	case EngineDB2:
		// SQL PL: a compound statement, or a routine, trigger or module
		// whose body holds statements of its own.
		switch at(0) {
		case "BEGIN":
			return true
		case "CREATE":
			i := 1
			if at(i) == "OR" && at(i+1) == "REPLACE" {
				i += 2
			}
			switch at(i) {
			case "PROCEDURE", "FUNCTION", "TRIGGER", "MODULE":
				return true
			}
		case "ALTER":
			return at(1) == "MODULE"
		}
	case EngineMSSQL:
		switch at(0) {
		case "DECLARE", "IF", "WHILE":
			return true
		case "BEGIN":
			switch at(1) {
			case "TRAN", "TRANSACTION", "DISTRIBUTED":
				return false
			}
			return true
		case "CREATE", "ALTER":
			i := 1
			if at(0) == "CREATE" && at(i) == "OR" && at(i+1) == "ALTER" {
				i += 2
			}
			switch at(i) {
			case "PROCEDURE", "PROC", "FUNCTION", "TRIGGER":
				return true
			}
		}
	}
	return false
}

// msVarSigil: on SQL Server a word may start with @ (a variable, @@ a
// function) or # (a temp table); it stays on the word, so @rollback is not
// ROLLBACK.
func msVarSigil(engine string, r rune) bool {
	return engine == EngineMSSQL && (r == '@' || r == '#')
}

// msRoutine reports a CREATE / ALTER of a procedure, function or trigger:
// its body is stored, not run.
func msRoutine(engine, stmt string) bool {
	w := leadWords(engine, stmt, 4)
	if len(w) < 2 || (w[0] != "CREATE" && w[0] != "ALTER") {
		return false
	}
	i := 1
	if w[0] == "CREATE" && len(w) > 3 && w[1] == "OR" && w[2] == "ALTER" {
		i = 3
	}
	switch w[i] {
	case "PROCEDURE", "PROC", "FUNCTION", "TRIGGER":
		return true
	}
	return false
}

// leadWords is a statement's first n words of code, upper-cased; n < 0
// takes them all.
func leadWords(engine, stmt string, n int) []string {
	var out []string
	code := codeOnly(engine, stmt)
	start := -1
	for i := 0; i <= len(code) && (n < 0 || len(out) < n); i++ {
		if i < len(code) && (code[i] == '_' || unicode.IsLetter(rune(code[i])) || unicode.IsDigit(rune(code[i])) || (start < 0 && msVarSigil(engine, rune(code[i])))) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, strings.ToUpper(code[start:i]))
			start = -1
		}
	}
	return out
}

// StatementAt returns the statement whose range holds offset (a byte
// offset into script), or the nearest one before it when offset sits
// between statements. ok is false for a script with no statements.
func StatementAt(engine, script string, offset int) (Stmt, bool) {
	stmts := Split(engine, script)
	if len(stmts) == 0 {
		return Stmt{}, false
	}
	best := stmts[0]
	for _, s := range stmts {
		if s.Start <= offset {
			best = s
		}
		if offset >= s.Start && offset <= s.End {
			return s, true
		}
	}
	return best, true
}

// skipper finds the parts of a script that are not code.
type skipper struct {
	engine, s  string
	start, end int // the last word seen
}

func newSkipper(engine, s string) *skipper { return &skipper{engine: engine, s: s} }

// sqlWord is the word at s[i]: digits in front are a number of their own, and
// inside a word $ is a letter.
func sqlWord(s string, i int) (start, end int) {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	start = i
	for i < len(s) && (isIdent(rune(s[i])) || s[i] >= 0x80 || s[i] == '$' && i > start) {
		i++
	}
	return start, i
}

// next returns where the string, quoted name or comment at i ends, or i when
// there is code. Call it from the front to the back, at every place that is
// not inside something it skipped or a word: what an E or a $ means depends on
// the word it belongs to.
func (k *skipper) next(i int) int {
	if i < k.end {
		return i
	}
	if c := k.s[i]; isIdent(rune(c)) || c >= 0x80 {
		k.start, k.end = sqlWord(k.s, i)
		return i
	}
	return skipNonCode(k.engine, k.s, i, i == k.end && strings.EqualFold(k.s[k.start:k.end], "e"))
}

// skipNonCode returns the index after a string, quoted identifier, comment
// or dollar-quoted body starting at i, or i when none starts there. An
// unterminated one runs to the end of the script.
// escape: an E stands directly before it. Use a skipper to go through a text.
func skipNonCode(engine, s string, i int, escape bool) int {
	c := s[i]
	switch {
	case c == '-' && strings.HasPrefix(s[i:], "--"):
		// MySQL takes "--" as a comment only before whitespace or a control
		// character: "--1" is minus minus one, and what follows is code.
		if engine == EngineMySQL && i+2 < len(s) && s[i+2] > ' ' && s[i+2] != 0x7f {
			return i
		}
		if engine == EnginePostgres || engine == EngineMSSQL {
			if j := strings.IndexAny(s[i:], "\r\n"); j >= 0 { // a lone CR ends it there
				return i + j + 1
			}
		}
		return lineEnd(s, i)
	case c == '#' && (engine == EngineMySQL || engine == EngineClickHouse || engine == EngineOpenSearch):
		return lineEnd(s, i)
	case c == '/' && strings.HasPrefix(s[i:], "//") && engine == EngineOpenSearch:
		return lineEnd(s, i)
	case engine == EngineMySQL && executableComment(s[i:]):
		// An executable comment is code to MySQL ("SELECT 1 /*!INTO
		// OUTFILE ...*/"), so it is not skipped like a comment.
		return i
	case c == '/' && strings.HasPrefix(s[i:], "/*"):
		// Postgres, ClickHouse and SQL Server nest block comments: "/* a /*
		// b */ c */" is one comment, and ending it at the first "*/" would
		// read c as code.
		depth := 1
		for j := i + 2; j+1 < len(s); j++ {
			switch {
			case s[j] == '*' && s[j+1] == '/':
				if depth--; depth == 0 {
					return j + 2
				}
				j++
			case s[j] == '/' && s[j+1] == '*' && (engine == EnginePostgres || engine == EngineClickHouse || engine == EngineMSSQL || engine == EngineDB2):
				depth++
				j++
			}
		}
		return len(s)
	case c == '\'':
		if engine == EngineOracle {
			if n, ok := oraQQuote(s, i); ok {
				return n
			}
		}
		// MySQL and ClickHouse strings take backslash escapes; Postgres
		// only in E'...'. Oracle, SQL Server and Db2 never.
		sqlStd := engine == EngineOracle || engine == EngineMSSQL || engine == EngineDB2
		backslash := engine == EngineMySQL || engine == EngineClickHouse || (!sqlStd && escape)
		return quoted(s, i, '\'', backslash)
	case c == '[' && engine == EngineMSSQL:
		return quoted(s, i, ']', false)
	case c == '"':
		return quoted(s, i, '"', engine == EngineMySQL || engine == EngineClickHouse)
	case c == '`' && (engine == EngineMySQL || engine == EngineClickHouse || engine == EngineOpenSearch):
		return quoted(s, i, '`', engine == EngineClickHouse)
	case c == '$' && (engine == EnginePostgres || engine == EngineClickHouse):
		// Postgres dollar quotes; ClickHouse heredocs ($$...$$, $tag$...$tag$).
		if tag, ok := dollarTag(s, i); ok {
			if j := strings.Index(s[i+len(tag):], tag); j >= 0 {
				return i + len(tag) + j + len(tag)
			}
			return len(s)
		}
	}
	return i
}

// executableComment: s starts with /*! or, on MariaDB, /*M!.
func executableComment(s string) bool {
	return strings.HasPrefix(s, "/*!") || strings.HasPrefix(s, "/*M!")
}

// oraQQuote reads Oracle's alternative quoting at the quote i: q'[...]',
// q'{...}', q'<...>', q'(...)' or q'X...X' for another character, also
// after N (nq'...'). n is the index after the closing quote.
func oraQQuote(s string, i int) (n int, ok bool) {
	if i == 0 || (s[i-1] != 'q' && s[i-1] != 'Q') || i+1 >= len(s) {
		return i, false
	}
	p := i - 2 // what is before the q
	if p >= 0 && (s[p] == 'n' || s[p] == 'N') {
		p--
	}
	if p >= 0 && isIdent(rune(s[p])) {
		return i, false
	}
	closer := s[i+1]
	switch closer {
	case '[':
		closer = ']'
	case '{':
		closer = '}'
	case '<':
		closer = '>'
	case '(':
		closer = ')'
	case ' ', '\t', '\n', '\r':
		return i, false
	}
	if j := strings.Index(s[i+2:], string(closer)+"'"); j >= 0 {
		return i + 2 + j + 2, true
	}
	return len(s), true
}

func lineEnd(s string, i int) int {
	if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(s)
}

// quoted skips a quoted run; a doubled quote is an escaped quote.
func quoted(s string, i int, q byte, backslash bool) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			if backslash {
				j++
			}
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(s)
}

// dollarTag reads a Postgres dollar-quote opener ($$ or $tag$) at i. A $
// after an identifier character is a positional parameter or part of a
// name ($1, a$b), not a quote.
func dollarTag(s string, i int) (string, bool) {
	for j := i + 1; j < len(s); j++ {
		c := rune(s[j])
		if c == '$' {
			return s[i : j+1], true
		}
		if s[j] < 0x80 && !isIdent(c) || (j == i+1 && unicode.IsDigit(c)) {
			return "", false
		}
	}
	return "", false
}

func isIdent(c rune) bool {
	return c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

// leadKeyword is the first keyword of a statement, upper-cased, past
// comments, whitespace and opening parentheses ("(SELECT 1)"). "" for a
// statement that is only comments.
func leadKeyword(engine, stmt string) string {
	i := 0
	skip := newSkipper(engine, stmt)
	for i < len(stmt) {
		c := stmt[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '(' {
			i++
			continue
		}
		if c == '-' || c == '#' || c == '/' {
			if n := skip.next(i); n > i {
				i = n
				continue
			}
		}
		break
	}
	j := i
	for j < len(stmt) && (stmt[j] == '_' || unicode.IsLetter(rune(stmt[j]))) {
		j++
	}
	return strings.ToUpper(stmt[i:j])
}

// readKeywords start statements that only read. Everything else is a
// write as far as read-only mode is concerned.
var readKeywords = map[string]bool{
	"SELECT": true, "WITH": true, "SHOW": true, "EXPLAIN": true,
	"VALUES": true, "TABLE": true, "DESCRIBE": true, "DESC": true,
}

// readLead reports a read keyword for engine: ClickHouse adds EXISTS
// (EXISTS TABLE t). Oracle and SQL Server read with SELECT and WITH only
// (their EXPLAIN PLAN / SHOWPLAN forms write a plan table or change the
// session).
func readLead(engine, k string) bool {
	if engine == EngineOracle || engine == EngineMSSQL {
		return k == "SELECT" || k == "WITH"
	}
	if engine == EngineDB2 {
		return k == "SELECT" || k == "WITH" || k == "VALUES"
	}
	return readKeywords[k] || (engine == EngineClickHouse && k == "EXISTS")
}

// msWriteWords can not appear in a read on SQL Server. T-SQL needs no
// semicolon between statements, so "SELECT 1 DELETE FROM t" is two
// statements in one; the transaction a read-only run is rolled back in
// does not stop EXEC of a procedure that commits, or OPENQUERY running on
// a linked server.
var msWriteWords = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE", "DROP", "CREATE", "ALTER",
	"EXEC", "EXECUTE", "GRANT", "REVOKE", "DENY", "BACKUP", "RESTORE", "DBCC",
	"KILL", "SHUTDOWN", "RECONFIGURE", "BULK", "INTO", "OPENQUERY", "OPENROWSET",
	"OPENDATASOURCE", "WRITETEXT", "UPDATETEXT", "BEGIN", "COMMIT", "ROLLBACK",
	"SAVE", "USE", "SET",
	// Not undone by the rollback: SETUSER changes the session's identity,
	// RAISERROR ... WITH LOG writes the error log, CHECKPOINT flushes, and
	// WAITFOR holds the connection. All reserved words, so no column has
	// the name unbracketed. DISABLE / ENABLE TRIGGER and Service Broker
	// SEND / RECEIVE are left out: the rollback undoes them, and they are
	// not reserved (a column named send stays readable).
	"SETUSER", "WAITFOR", "RAISERROR", "CHECKPOINT",
}

// msWriteWord is the first of msWriteWords in a SQL Server statement's
// code, or "".
func msWriteWord(words map[string]bool) string {
	for _, w := range msWriteWords {
		if words[w] {
			return w
		}
	}
	// T-SQL ends a number where it no longer reads as one: 1DELETE is 1 and
	// DELETE. No unbracketed name starts with a digit.
	for w := range words {
		n := strings.TrimPrefix(w, "$")
		if n == "" || n[0] < '0' || n[0] > '9' {
			continue
		}
		n = msHex.ReplaceAllString(n, "")
		for _, k := range msWriteWords {
			if strings.HasSuffix(n, k) {
				return k
			}
		}
	}
	return ""
}

var msHex = regexp.MustCompile(`^0X[0-9A-F]*`)

// pgEffectFuncs do something a READ ONLY transaction neither refuses nor
// undoes: end other sessions, touch the server, or run SQL given as text
// (which hides any of the others). The ones with a * are prefixes. It is a
// list, so functions of the database's own stay out: what the login may do is
// the real limit.
var pgEffectFuncs = []string{
	"pg_terminate_backend", "pg_cancel_backend", "pg_reload_conf", "pg_rotate_logfile", "pg_switch_wal", "pg_switch_xlog",
	"pg_logical_emit_message", "pg_promote", "pg_create_*", "pg_drop_*", "pg_backup_*", "pg_start_backup", "pg_stop_backup",
	"pg_copy_*", "pg_replication_*", "pg_logical_slot_*", "pg_wal_replay_*", "pg_stat_reset*", "pg_stat_statements_reset",
	"pg_file_*", "lo_export", "lo_import", "dblink*", "query_to_xml*", "ts_stat", "ts_rewrite", "pg_advisory_lock*", "pg_try_advisory_lock*", "crosstab*", "connectby", "xpath_table",
}

// pgEffectFunc is the first of pgEffectFuncs a statement calls, by a plain or
// a quoted name, or "". Only a name before a "(" is a call: pg_replication_slots
// is a view.
func pgEffectFunc(stmt string) string {
	name, isName := "", false // the last name, while nothing but space followed
	skip := newSkipper(EnginePostgres, stmt)
	for i := 0; i < len(stmt); {
		n := skip.next(i)
		switch {
		case n > i && stmt[i] == '"':
			if i > 1 && stmt[i-1] == '&' && (stmt[i-2] == 'U' || stmt[i-2] == 'u') {
				return `a name written as U&"..."` // it can spell anything
			}
			name, isName = strings.ReplaceAll(strings.Trim(stmt[i:n], `"`), `""`, `"`), true
		case n > i && stmt[i] != '-' && stmt[i] != '/':
			isName = false // a string
		case n > i: // a comment is a space
		case stmt[i] == '(':
			if isName {
				for _, f := range pgEffectFuncs {
					if p, ok := strings.CutSuffix(f, "*"); name == f || ok && strings.HasPrefix(name, p) {
						return name
					}
				}
			}
			isName = false
		case isIdent(rune(stmt[i])) || stmt[i] >= 0x80:
			_, n = sqlWord(stmt, i)
			// The prefix of a string or quoted name (E'', U&"") is no name.
			name, isName = strings.ToLower(stmt[i:n]), true
		case unicode.IsSpace(rune(stmt[i])):
		default:
			isName = false
		}
		i = max(n, i+1)
	}
	return ""
}

// IsRead reports whether a statement only reads: it starts with a read
// keyword and has none of the forms that write under one - a data-changing
// CTE (WITH d AS (DELETE ...)), EXPLAIN ANALYZE (which runs the statement),
// or SELECT ... INTO (a new table on Postgres, a file or variables on
// MySQL). On OpenSearch a console block reads when its method and endpoint
// do (osRESTRead).
func IsRead(engine, stmt string) bool {
	switch engine {
	case EngineOpenSearch:
		return osIsRead(stmt)
	case EngineRedis:
		return rdIsRead(stmt)
	}
	return sqlIsRead(engine, stmt)
}

func sqlIsRead(engine, stmt string) bool {
	lead := leadKeyword(engine, stmt)
	if !readLead(engine, lead) {
		return false
	}
	words := codeWords(engine, stmt)
	switch {
	case words["INTO"]:
		return false
	case lead == "WITH" && (words["INSERT"] || words["UPDATE"] || words["DELETE"] || words["MERGE"]):
		return false
	case lead == "EXPLAIN" && (words["ANALYZE"] || words["ANALYSE"] || explainQuotedOption(engine, stmt)):
		// PostgreSQL takes both spellings; either runs the statement. An
		// option may also be written as a quoted name ("analyze",
		// U&"\0061nalyze"), which codeWords does not see.
		return false
	case engine == EngineOracle && lead == "WITH" && (words["FUNCTION"] || words["PROCEDURE"]):
		// WITH FUNCTION: PL/SQL in the query, which may be an autonomous
		// transaction.
		return false
	case engine == EngineMSSQL && msWriteWord(words) != "":
		return false
	case engine == EngineDB2 && (words["INSERT"] || words["UPDATE"] || words["DELETE"] || words["MERGE"]):
		// A data-change table reference: SELECT ... FROM FINAL TABLE
		// (INSERT ...) runs the INSERT.
		return false
	case seqNext(engine, stmt, words):
		// A sequence moves on in a read, and no rollback takes it back.
		return false
	}
	return true
}

// seqNext reports a statement that takes a sequence's next value, which
// no rollback undoes.
func seqNext(engine, stmt string, words map[string]bool) bool {
	switch engine {
	case EngineMSSQL:
		return words["NEXT"] && words["VALUE"]
	case EngineDB2:
		return (words["NEXT"] && words["VALUE"]) || words["NEXTVAL"] || quotedMember(engine, stmt, "NEXTVAL")
	case EngineOracle:
		return words["NEXTVAL"] || quotedMember(engine, stmt, "NEXTVAL")
	}
	return false
}

// quotedMember reports want written as a double-quoted name after a dot
// (seq."NEXTVAL"). codeOnly blanks quoted identifiers, so that form has no
// NEXTVAL word. Quoted names are case-sensitive ("nextval" is another
// name), and one not after a dot is a column alias, not a pseudo-column.
func quotedMember(engine, stmt, want string) bool {
	prev := byte(0)
	skip := newSkipper(engine, stmt)
	for i := 0; i < len(stmt); {
		n := skip.next(i)
		if n <= i {
			if c := stmt[i]; c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				prev = c
			}
			i++
			continue
		}
		if stmt[i] == '"' {
			if prev == '.' && n-i >= 2 && stmt[i+1:n-1] == want {
				return true
			}
			prev = '"'
		}
		i = n
	}
	return false
}

// explainQuotedOption reports a PostgreSQL EXPLAIN whose option list has a
// quoted name in it: EXPLAIN ("analyze") or EXPLAIN (U&"\0061nalyze")
// runs the statement, and codeWords cannot see the option through the
// quotes. A quoted name there is refused whatever it spells.
func explainQuotedOption(engine, stmt string) bool {
	if engine != EnginePostgres {
		return false
	}
	seenExplain, depth := false, 0
	skip := newSkipper(engine, stmt)
	for i := 0; i < len(stmt); {
		n := skip.next(i)
		if n > i {
			if depth > 0 && stmt[i] == '"' {
				return true
			}
			i = n
			continue
		}
		c := stmt[i]
		switch {
		case !seenExplain && (c == 'E' || c == 'e') && len(stmt) >= i+7 && strings.EqualFold(stmt[i:i+7], "EXPLAIN"):
			seenExplain = true
			i += 7
			continue
		case seenExplain && depth == 0 && c == '(':
			depth = 1
		case depth > 0 && c == '(':
			depth++
		case depth > 0 && c == ')':
			depth--
			if depth == 0 {
				return false
			}
		case seenExplain && depth == 0 && c != ' ' && c != '\t' && c != '\n' && c != '\r':
			// No option list: the old form (EXPLAIN ANALYZE ...) has no
			// quoted options.
			return false
		}
		i++
	}
	return depth > 0
}

// codeWords is the set of upper-cased words in a statement's code (strings,
// quoted identifiers and comments left out). An identifier like
// update_time is one word, not UPDATE.
func codeWords(engine, stmt string) map[string]bool {
	out := map[string]bool{}
	code := strings.ToUpper(codeOnly(engine, stmt))
	start := -1
	for i, r := range code {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || (start < 0 && msVarSigil(engine, r)) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out[code[start:i]] = true
			start = -1
		}
	}
	if start >= 0 {
		out[code[start:]] = true
	}
	return out
}

// returnsRows: statements a MySQL session runs as a query (rows) rather
// than an exec (affected count). CALL may return rows; its affected count
// is lost, which is what the mysql CLI shows for it too.
func returnsRows(engine, stmt string) bool {
	k := leadKeyword(engine, stmt)
	return readLead(engine, k) || k == "CALL" || k == "CHECK" || k == "ANALYZE" ||
		k == "OPTIMIZE" || k == "REPAIR" || k == "HELP"
}

// CheckReadOnly refuses a statement read-only mode must not run. It is one
// of three guards: the session is also opened read-only and every
// statement runs in a READ ONLY transaction that is rolled back. The
// keyword check is what stops MySQL DDL, which commits implicitly and so
// escapes the transaction. OpenSearch has neither session nor
// transaction: this check is all there is.
func CheckReadOnly(engine, stmt string) error {
	switch engine {
	case EngineOpenSearch:
		return osCheckReadOnly(stmt)
	case EngineRedis:
		return rdCheckReadOnly(stmt)
	}
	return sqlCheckReadOnly(engine, stmt)
}

func sqlCheckReadOnly(engine, stmt string) error {
	k := leadKeyword(engine, stmt)
	if !readLead(engine, k) {
		return fmt.Errorf("read-only connection: %s statements are not allowed", strings.ToLower(orWord(k)))
	}
	if engine == EngineMSSQL {
		if w := msWriteWord(codeWords(engine, stmt)); w != "" {
			return fmt.Errorf("read-only connection: %s is not allowed (T-SQL runs a second statement without a semicolon)", w)
		}
	}
	if seqNext(engine, stmt, codeWords(engine, stmt)) {
		return fmt.Errorf("read-only connection: taking a sequence's next value is a write no rollback undoes")
	}
	if engine == EngineOracle && k == "WITH" && !sqlIsRead(engine, stmt) {
		if w := codeWords(engine, stmt); w["FUNCTION"] || w["PROCEDURE"] {
			return fmt.Errorf("read-only connection: WITH FUNCTION / PROCEDURE (PL/SQL in a query) is not allowed")
		}
	}
	if engine == EngineDB2 && !sqlIsRead(engine, stmt) {
		if w := codeWords(engine, stmt); w["INSERT"] || w["UPDATE"] || w["DELETE"] || w["MERGE"] {
			return fmt.Errorf("read-only connection: a query over INSERT / UPDATE / DELETE / MERGE (FINAL TABLE, OLD TABLE) writes")
		}
	}
	if !sqlIsRead(engine, stmt) {
		return fmt.Errorf("read-only connection: this %s writes (a data-changing WITH, EXPLAIN ANALYZE or SELECT ... INTO)", strings.ToLower(k))
	}
	if engine == EnginePostgres {
		if f := pgEffectFunc(stmt); f != "" {
			return fmt.Errorf("read-only connection: %s is not allowed (it has an effect no read-only transaction holds back)", f)
		}
	}
	if engine == EngineMySQL {
		if code := codeOnly(engine, stmt); strings.Contains(code, "/*!") || strings.Contains(code, "/*M!") {
			// Whether the server runs its text depends on the version.
			return fmt.Errorf("read-only connection: executable comments (/*! ... */) are not allowed")
		}
		// SELECT ... INTO OUTFILE / DUMPFILE writes a file on the server,
		// which no transaction mode stops.
		code := strings.ToUpper(codeOnly(engine, stmt))
		if strings.Contains(code, "OUTFILE") || strings.Contains(code, "DUMPFILE") {
			return fmt.Errorf("read-only connection: SELECT ... INTO OUTFILE / DUMPFILE is not allowed")
		}
	}
	return nil
}

func orWord(k string) string {
	if k == "" {
		return "these"
	}
	return k
}

// codeOnly blanks out strings, quoted identifiers and comments, so a
// keyword search does not match inside them.
func codeOnly(engine, s string) string {
	var b strings.Builder
	skip := newSkipper(engine, s)
	for i := 0; i < len(s); {
		if n := skip.next(i); n > i {
			b.WriteByte(' ')
			i = n
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

var msImplicitTran = regexp.MustCompile(`(?i)(?:^|[^A-Z_$#@])SET +(?:\w+ *, *)*(?:IMPLICIT_TRANSACTIONS|ANSI_DEFAULTS) *(?:, *\w+ *)* +ON\b`)

// plainSpaces writes every kind of white space, control characters included, as
// a space.
func plainSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
}

// MyOpenTxProbe is what MySQL and MariaDB refuse (MyOpenTxError) while a
// transaction is open, the only way to ask any login has. It changes nothing
// but the next transaction, so use it on a session that is done.
const (
	MyOpenTxProbe = "SET TRANSACTION READ WRITE"
	MyOpenTxError = "ERROR 1568"
)

// IsTxControl reports a statement that opens or ends a transaction
// (BEGIN, START, COMMIT, END, ROLLBACK, SAVEPOINT, RELEASE, ABORT). On
// Oracle BEGIN opens a PL/SQL block. On SQL Server only BEGIN TRAN
// counts, and anywhere in the statement: a DECLARE batch runs as one and
// can open a transaction half way (a routine's body only defines one).
func IsTxControl(engine, stmt string) bool {
	w := leadWords(engine, stmt, 2)
	second := ""
	if len(w) > 1 {
		second = w[1]
	}
	switch engine {
	case EngineOracle:
		switch leadKeyword(engine, stmt) {
		case "COMMIT", "ROLLBACK", "SAVEPOINT":
			return true
		case "SET":
			return second == "TRANSACTION"
		}
		return false
	case EngineDB2:
		// BEGIN opens a compound statement, not a transaction.
		switch leadKeyword(engine, stmt) {
		case "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE":
			return true
		}
		return false
	case EngineMySQL:
		// Without autocommit what follows waits for a COMMIT.
		// Any mention counts: missed, the change would be lost without a word.
		if leadKeyword(engine, stmt) == "SET" && strings.Contains(strings.ToUpper(stmt), "AUTOCOMMIT") {
			return true
		}
	case EngineMSSQL:
		if !msRoutine(engine, stmt) && msImplicitTran.MatchString(plainSpaces(codeOnly(engine, stmt))) {
			return true
		}
		words := w
		if blockStmt(engine, stmt) && !msRoutine(engine, stmt) {
			words = leadWords(engine, stmt, -1)
		}
		for i, k := range words {
			switch k {
			case "COMMIT", "ROLLBACK", "SAVE":
				return true
			case "BEGIN":
				if i+1 < len(words) {
					switch words[i+1] {
					case "TRAN", "TRANSACTION", "DISTRIBUTED":
						return true
					}
				}
			}
		}
		return false
	}
	switch leadKeyword(engine, stmt) {
	case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE", "ABORT":
		return true
	}
	return false
}

// secretRE matches a quoted secret after PASSWORD (CREATE / ALTER ROLE,
// SET PASSWORD [FOR user] =), IDENTIFIED [WITH plugin] BY and REPLACE (the
// old password of a MySQL ALTER USER). Quotes may be doubled or, on MySQL,
// backslash-escaped.
var secretRE = regexp.MustCompile(`(?i)(\bPASSWORD\s+FOR\s+\S+?\s*=\s*|\b(?:OLD_)?PASSWORD\s*(?:=\s*)?|\bIDENTIFIED\s+(?:WITH\s+\S+\s+)?BY\s+|\bREPLACE\s+)(N?'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.|"")*")`)

// Oracle passwords are usually unquoted: IDENTIFIED BY secret [REPLACE
// old], IDENTIFIED BY VALUES 'hash'.
var (
	oraSecretRE  = regexp.MustCompile(`(?i)(\bIDENTIFIED\s+BY\s+(?:VALUES\s+)?)('(?:[^']|'')*'|"(?:[^"]|"")*"|[^\s;'"]+)`)
	oraReplaceRE = regexp.MustCompile(`(?i)(\bIDENTIFIED\s+BY\s+(?:VALUES\s+)?'\*\*\*'\s+REPLACE\s+)('(?:[^']|'')*'|"(?:[^"]|"")*"|[^\s;'"]+)`)
)

// Db2 passwords follow USING, unquoted or quoted: CONNECT TO db USER u
// USING secret, SET ENCRYPTION PASSWORD = 'x' (the generic pattern). A
// federation user mapping carries one as an option, REMOTE_PASSWORD
// 'x' (also after SET / ADD in ALTER USER MAPPING), which the generic
// pattern misses: the _ is a word character, so no \b before PASSWORD.
var (
	db2SecretRE       = regexp.MustCompile(`(?i)(\bUSER\s+\S+\s+USING\s+)('(?:[^']|'')*'|"(?:[^"]|"")*"|[^\s;'"]+)`)
	db2RemotePasswdRE = regexp.MustCompile(`(?i)(\bREMOTE_PASSWORD\s+)('(?:[^']|'')*')`)
)

// RedactSecrets hides quoted passwords in a statement before it is stored
// (audit log, LLM activity). Comments go first - "IDENTIFIED /*x*/ BY
// 'pw'" would otherwise slip past the patterns - and are worth nothing in
// a stored statement anyway.
func RedactSecrets(engine, stmt string) string {
	switch engine {
	case EngineOpenSearch:
		return osRedact(stmt)
	case EngineRedis:
		return rdRedact(stmt)
	}
	out := secretRE.ReplaceAllString(stripComments(engine, stmt), "${1}'***'")
	if engine == EngineOracle {
		out = oraSecretRE.ReplaceAllString(out, "${1}'***'")
		out = oraReplaceRE.ReplaceAllString(out, "${1}'***'")
	}
	if engine == EngineDB2 {
		out = db2SecretRE.ReplaceAllString(out, "${1}'***'")
		out = db2RemotePasswdRE.ReplaceAllString(out, "${1}'***'")
	}
	return out
}

// stripComments replaces each comment with one space, leaving strings and
// quoted identifiers (and MySQL executable comments, which are code) as
// they are.
func stripComments(engine, s string) string {
	var b strings.Builder
	skip := newSkipper(engine, s)
	for i := 0; i < len(s); {
		if n := skip.next(i); n > i {
			if c := s[i]; c == '-' || c == '#' || c == '/' {
				b.WriteByte(' ')
			} else {
				b.WriteString(s[i:n])
			}
			i = n
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
