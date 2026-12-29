package ssh

import "strings"

// shellWord is one word as the remote shell will see it, quotes removed.
// dynamic: the shell may still turn it into other words ($VAR, a glob
// that can match a name with a dash in front).
type shellWord struct {
	text    string
	dynamic bool
}

// shellSegments cuts a line into commands and words the way a POSIX shell
// does. ok is false for syntax this small grammar does not cover: the caller
// asks then.
func shellSegments(line string) (segs [][]shellWord, ok bool) {
	var seg []shellWord
	var w strings.Builder
	inWord, dyn := false, false
	endWord := func() {
		if inWord {
			seg = append(seg, shellWord{w.String(), dyn})
			w.Reset()
			inWord, dyn = false, false
		}
	}
	endSeg := func() {
		endWord()
		if len(seg) > 0 {
			segs, seg = append(segs, seg), nil
		}
	}
	isVar := func(i int) bool {
		return i+1 < len(line) && (line[i+1] == '_' || line[i+1]|0x20 >= 'a' && line[i+1]|0x20 <= 'z')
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
		case '<': // plain input redirection: the file name becomes its own word
			if i+1 < len(line) && strings.IndexByte("<>&(", line[i+1]) >= 0 {
				return nil, false
			}
			endWord()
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
		case '>', '`', '(', ')', '{', '}', '\\':
			return nil, false
		case '#':
			if !inWord {
				return nil, false
			}
			w.WriteByte(c)
		default:
			if strings.IndexByte("*?[", c) >= 0 && (w.Len() == 0 || w.String()[0] == '-') {
				dyn = true // may expand to a file named like an option
			}
			inWord = true
			w.WriteByte(c)
		}
	}
	endSeg()
	return segs, true
}
