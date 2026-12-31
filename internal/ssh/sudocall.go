package ssh

// Does a command call sudo? Asked before the question to the user, and only to
// find out whether the saved password is needed (runsudo.go): a sudo missed
// here fails on the host with a hint for the LLM, one too many costs a question.

import (
	"path"
	"strings"
)

// sudoWrappers come before the command itself and turn into it. Not timeout,
// xargs, find -exec or sh -c: they start sudo as a child of their own, for
// which the login the app opened does not count.
var sudoWrappers = map[string]bool{"env": true, "nice": true, "ionice": true, "nohup": true, "stdbuf": true, "exec": true, "command": true, "time": true,
	"then": true, "do": true, "else": true, "if": true, "elif": true, "while": true, "until": true, "!": true, "{": true}

// UsesSudo reports whether the command calls this login's sudo: where a
// command name stands, not in an argument or a text.
func UsesSudo(command string) bool {
	r := shellReader{text: command, lastLine: map[string]int{}}
	at := 0
	for line := range strings.Lines(command) {
		r.lastLine[strings.TrimSpace(line)] = at
		at += len(line)
	}
	r.read(0, 0)
	for _, code := range r.code {
		for _, seg := range splitSegments(code) {
			if segmentCallsSudo(strings.Fields(seg)) {
				return true
			}
		}
	}
	return false
}

func segmentCallsSudo(words []string) bool {
	prev, target := "", false // target: what a redirection goes to
	for _, tok := range words {
		name := path.Base(tok)
		if target {
			target = false
			continue
		}
		if op := strings.TrimLeft(tok, "0123456789"); op != "" && (op[0] == '<' || op[0] == '>') {
			target = strings.Trim(op, "<>") == ""
			continue
		}
		switch {
		case name == "sudo" && !isEnvAssignment(tok):
			return true
		case prev == "command" && (tok == "-v" || tok == "-V"):
			return false
		case isEnvAssignment(tok) || sudoWrappers[name]:
		case prev != "" && (prev[0] == '-' || tok[0] == '-' || tok[0] >= '0' && tok[0] <= '9'):
			// An option, its value or a number belongs to what stands before it.
		default:
			return false
		}
		prev = name
	}
	return false
}

// shellReader goes over a command once and collects its code: the command and
// each substitution in it, without quoted text ("_" stands for it, unless it is a plain word), comments
// and the lines of a heredoc. Not known to it: a case pattern's ) in a $( ), a #
// in a [[ =~ ]], backticks in backticks and a shift in a $(( )).
type shellReader struct {
	text     string
	pos      int
	code     []string
	heredocs []string       // the end words of those that start after this line
	lastLine map[string]int // where a line of this text comes last
}

// maxShellDepth is deeper than any substitution one writes.
const maxShellDepth = 50

// read collects code up to the unquoted closer (0: the end) and passes it.
func (r *shellReader) read(closer byte, depth int) {
	if depth > maxShellDepth {
		r.pos = len(r.text)
		return
	}
	var out strings.Builder
	defer func() { r.code = append(r.code, out.String()) }()
	open, starts := 0, true // parentheses; at the start of a word
	for r.pos < len(r.text) {
		c := r.text[r.pos]
		r.pos++
		started := starts
		starts = false
		switch {
		case c == closer && open == 0:
			return
		case c == '\\':
			if r.pos < len(r.text) {
				if e := r.text[r.pos]; e == '\n' {
					starts = started
				} else if strings.IndexByte(" \t;&|()#", e) >= 0 {
					out.WriteByte('_')
				} else {
					out.WriteByte(e)
				}
				r.pos++
			}
		case c == '#' && started:
			for r.pos < len(r.text) && r.text[r.pos] != '\n' && (closer != '`' || r.text[r.pos] != '`') {
				r.pos++
			}
		case c == '\'':
			from := r.pos
			r.skipPast("'")
			out.WriteString(plainWord(r.text[from:r.pos], '\''))
		case c == '"':
			from := r.pos
			r.quoted(depth)
			out.WriteString(plainWord(r.text[from:r.pos], '"'))
		case c == '`' || c == '$':
			if !r.substitution(c, depth, false) {
				out.WriteByte(c)
				continue
			}
			out.WriteByte('_')
		case c == '<' && r.next("<<"): // a here-string
			r.pos += 2
			out.WriteString(" <")
		case c == '<' && r.next("<"):
			r.pos++
			r.heredoc()
			out.WriteByte(' ')
		case c == '\n':
			out.WriteByte(c)
			starts = true
			r.skipHeredocs()
		case c == '&' && r.pos > 1 && r.text[r.pos-2] == '>': // 2>&1
			out.WriteByte('_')
		case strings.IndexByte(";&|()", c) >= 0:
			if c == '(' {
				open++
			} else if c == ')' && open > 0 {
				open--
			}
			out.WriteByte(';')
			starts = true
		default:
			out.WriteByte(c)
			starts = c == ' ' || c == '\t' || c == '\r'
		}
	}
}

// plainWord is a quoted text that may be a name ("sudo", '/usr/bin/sudo') as it
// is, and "_" for any other.
func plainWord(s string, quote byte) string {
	s = strings.TrimSuffix(s, string(quote))
	for i := range len(s) {
		if c := s[i]; !(c == '/' || c == '-' || c == '.' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return "_"
		}
	}
	return s
}

func (r *shellReader) next(s string) bool { return strings.HasPrefix(r.text[r.pos:], s) }

func (r *shellReader) skipPast(s string) {
	if n := strings.Index(r.text[r.pos:], s); n >= 0 {
		r.pos += n + len(s)
	} else {
		r.pos = len(r.text)
	}
}

// quoted passes a text in double quotes, collecting its substitutions.
func (r *shellReader) quoted(depth int) {
	for r.pos < len(r.text) {
		c := r.text[r.pos]
		r.pos++
		switch c {
		case '"':
			return
		case '\\':
			r.pos++
		case '`', '$':
			if c == '`' || !r.next("'") { // $' is a plain $ in here
				r.substitution(c, depth, true)
			}
		}
	}
	r.pos = len(r.text)
}

// substitution passes what follows a ` or a $, if it is one.
func (r *shellReader) substitution(c byte, depth int, inQuotes bool) bool {
	if depth > maxShellDepth {
		r.pos = len(r.text)
		return true
	}
	switch {
	case c == '`':
		r.read('`', depth+1)
	case r.next("("): // $(( too: its words are no command names
		r.pos++
		r.read(')', depth+1)
	case r.next("{"):
		r.pos++
		r.expansion(depth+1, inQuotes)
	case r.next("$"): // $$, the shell's pid
		r.pos++
	case r.next("'"): // $'it\'s'
		r.pos++
		for r.pos < len(r.text) && r.text[r.pos] != '\'' {
			if r.text[r.pos] == '\\' {
				r.pos++
			}
			r.pos++
		}
		r.pos = min(r.pos+1, len(r.text))
	default:
		return false
	}
	return true
}

// expansion passes a ${...}, which can hold others and quotes.
func (r *shellReader) expansion(depth int, inQuotes bool) {
	for depth <= maxShellDepth && r.pos < len(r.text) {
		c := r.text[r.pos]
		r.pos++
		switch c {
		case '}':
			return
		case '\\':
			r.pos++
		case '\'':
			// In double quotes it is a plain character (${x:-it's}) or a
			// quote (${x#'"'}), depending on what stands before.
			if !inQuotes || r.next(`"'`) {
				r.skipPast("'")
			}
		case '"':
			r.quoted(depth)
		case '`', '$':
			r.substitution(c, depth, inQuotes)
		}
	}
	r.pos = len(r.text)
}

// heredoc notes the end word after a <<.
func (r *shellReader) heredoc() {
	if r.next("-") {
		r.pos++
	}
	for r.next(" ") || r.next("\t") {
		r.pos++
	}
	from := r.pos
	for r.pos < len(r.text) && strings.IndexByte(" \t\r\n;&|<>()", r.text[r.pos]) < 0 {
		q := r.text[r.pos]
		r.pos++
		if q == '\'' || q == '"' {
			r.skipPast(string(q))
		}
	}
	if word := strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(r.text[from:r.pos]); word != "" {
		r.heredocs = append(r.heredocs, word)
	}
}

// skipHeredocs passes the lines of the heredocs that begin here. One whose end
// line does not come was none (1<<n).
func (r *shellReader) skipHeredocs() {
	for _, end := range r.heredocs {
		if at, ok := r.lastLine[end]; !ok || at < r.pos {
			continue
		}
		for r.pos < len(r.text) {
			line, _, _ := strings.Cut(r.text[r.pos:], "\n")
			r.pos = min(r.pos+len(line)+1, len(r.text))
			if strings.TrimSpace(line) == end {
				break
			}
		}
	}
	r.heredocs = nil
}
