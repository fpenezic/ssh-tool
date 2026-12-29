package ssh

import (
	"strings"
	"unicode"
)

// shellWord is one word as the remote shell will see it, quotes removed.
// dynamic: the shell may still turn it into other words ($VAR, a glob
// that can match a name with a dash in front).
type shellWord struct {
	text    string
	dynamic bool
	// glob: it may become several words, none of them an option.
	glob bool
}

// shellSigns writes the typographic quotes, dashes and spaces PowerShell takes
// for the plain ones as those.
var shellSigns = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'", "\u201a", "'", "\u201b", "'",
	"\u201c", `"`, "\u201d", `"`, "\u201e", `"`,
	"\u2013", "-", "\u2014", "-", "\u2015", "-",
	"\u00a0", " ", "\u1680", " ", "\u2000", " ", "\u2001", " ", "\u2002", " ", "\u2003", " ", "\u2004", " ",
	"\u2005", " ", "\u2006", " ", "\u2007", " ", "\u2008", " ", "\u2009", " ", "\u200a", " ", "\u202f", " ",
	"\u205f", " ", "\u3000", " ", "\u0085", " ", "\v", " ", "\f", " ")

// shellSegments cuts a line into commands and words the way a POSIX shell
// does. ok is false for syntax this small grammar does not cover: the caller
// asks then.
func shellSegments(line string) (segs [][]shellWord, ok bool) {
	var seg []shellWord
	var w strings.Builder
	inWord, dyn, glob, file, lost := false, false, false, false, false
	endWord := func() {
		if inWord {
			if !file { // what follows < is a file, wherever it stands
				seg = append(seg, shellWord{w.String(), dyn, glob})
			}
			file = false
			w.Reset()
			inWord, dyn, glob = false, false, false
		}
	}
	endSeg := func() {
		endWord()
		lost = lost || file // "<" without a name
		file = false
		if len(seg) > 0 {
			segs, seg = append(segs, seg), nil
		}
	}
	isVar := func(i int) bool {
		return i+1 < len(line) && (line[i+1] == '_' || line[i+1]|0x20 >= 'a' && line[i+1]|0x20 <= 'z')
	}
	if shellSigns.Replace(line) != line || strings.ContainsFunc(line, func(r rune) bool {
		return r != ' ' && r != '\t' && r != '\n' && r != '\r' && (unicode.IsSpace(r) || unicode.IsControl(r))
	}) {
		return nil, false
	}
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			endWord()
		case '\n', '\r', ';', '|':
			endSeg()
		case '&': // "&&" only; a lone & puts a job in the background
			if i+1 >= len(line) || line[i+1] != '&' {
				return nil, false
			}
			i++
			endSeg()
		case '<': // plain input redirection
			if i+1 < len(line) && strings.IndexByte("<>&(", line[i+1]) >= 0 {
				return nil, false
			}
			// "2<file": the number belongs to the redirection.
			if lost = lost || file || inWord && strings.Trim(w.String(), "0123456789") == ""; lost {
				return nil, false
			}
			endWord()
			file = true
		case '\'':
			end := strings.IndexByte(line[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			text := line[i+1 : i+1+end]
			// The server's shell may be another one: cmd.exe knows no single
			// quotes, so these signs would act there, and in fish a \ keeps
			// the closing quote from closing.
			if strings.ContainsAny(text, "&|<>\"\r\n") || strings.HasSuffix(text, `\`) {
				return nil, false
			}
			// bash evaluates some arguments once more (test -v 'a[$(id)]').
			if strings.Contains(text, "$(") || strings.Contains(text, "${") || strings.Contains(text, "`") {
				return nil, false
			}
			w.WriteString(text)
			inWord = true
			i += end + 1
		case '"':
			inWord = true
			for i++; ; i++ {
				if i >= len(line) || strings.IndexByte("`\r\n", line[i]) >= 0 {
					return nil, false
				}
				if line[i] == '"' {
					break
				}
				if line[i] == '\\' && (i+1 >= len(line) || strings.IndexByte("$`\"\\\n", line[i+1]) >= 0) {
					return nil, false
				}
				if line[i] == '$' {
					if !isVar(i) {
						return nil, false
					}
					dyn = true
				}
				w.WriteByte(line[i])
			}
		case '$':
			if !isVar(i) {
				return nil, false
			}
			inWord, dyn = true, true
			w.WriteByte(c)
		case '>', '`', '(', ')', '{', '}', '\\', '^': // cmd.exe: ^" opens no quotes
			return nil, false
		case '#':
			if !inWord {
				return nil, false
			}
			w.WriteByte(c)
		default:
			if strings.IndexByte("*?[", c) >= 0 {
				if w.Len() == 0 || w.String()[0] == '-' {
					dyn = true // may expand to a file named like an option
				}
				glob = true
			}
			inWord = true
			w.WriteByte(c)
		}
	}
	endSeg()
	return segs, !lost
}
