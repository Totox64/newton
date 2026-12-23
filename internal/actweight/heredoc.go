package actweight

import "strings"

// heredoc is a here-document announced on the current line, whose body starts on the next one.
type heredoc struct {
	end    string // closing line
	indent bool   // "<<-": tabs may precede the closing line
}

// closes reports whether line is the closing line of the here-document.
func (h heredoc) closes(line string) bool {
	if h.indent {
		line = strings.TrimLeft(line, "\t")
	}
	return line == h.end
}

// shellContext is the quoting state of one level of the command: inside double quotes, or in code, which a
// "$(" reopens within double quotes.
type shellContext struct {
	quoted bool
	parens int // parentheses opened in this code level
}

// stripHeredocs replaces the body and the closing line of every here-document with a ";", so that their text is
// never read as commands. The rest of the opening line is kept. A here-document without its closing line is left as is.
func stripHeredocs(cmd string) string {
	keep := func(comment string) string { return comment }
	return replaceHeredocs(cmd, keep, func([]heredoc, string) string { return ";" })
}

// maskHeredocs hides the words of every here-document body and comment. Blanks, quotes, separators and closing lines
// are kept: the command is split into the same segments as before.
func maskHeredocs(cmd string) string {
	return replaceHeredocs(cmd, maskWords, func(docs []heredoc, text string) string {
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if len(docs) > 0 && docs[0].closes(line) {
				docs = docs[1:]
				continue
			}
			lines[i] = maskWords(line)
		}
		return strings.Join(lines, "\n")
	})
}

// maskWords replaces every byte of text which plays no part in splitting a command.
func maskWords(text string) string {
	masked := []byte(text)
	for i, c := range masked {
		if strings.IndexByte(" \t\r;&|<>()#\"'`\\", c) < 0 {
			masked[i] = '_'
		}
	}
	return string(masked)
}

// replaceHeredocs replaces the text of the here-documents opened on a same line, from the newline which ends that
// line to the last closing line, with what repl returns. Each comment outside them is replaced with what comment returns.
func replaceHeredocs(cmd string, comment func(string) string, repl func(docs []heredoc, text string) string) string {
	var out strings.Builder
	var pending []heredoc
	stack := []shellContext{{}}
	for i := 0; i < len(cmd); {
		ctx := &stack[len(stack)-1]
		n := 1 // bytes copied as they are
		switch c := cmd[i]; {
		case c == '\\':
			n = 2
		case c == '$' && strings.HasPrefix(cmd[i:], "$("):
			stack = append(stack, shellContext{})
			n = 2
		case ctx.quoted:
			ctx.quoted = c != '"'
		case c == '"':
			ctx.quoted = true
		case c == '\'':
			if end := strings.IndexByte(cmd[i+1:], '\''); end >= 0 {
				n = end + 2
			} else {
				n = len(cmd) - i
			}
		case c == '#' && (i == 0 || strings.IndexByte(" \t\r\n;&|()", cmd[i-1]) >= 0):
			if n = strings.IndexByte(cmd[i:], '\n'); n < 0 {
				n = len(cmd) - i
			}
			out.WriteString(comment(cmd[i : i+n]))
			i += n
			continue
		case c == '(':
			ctx.parens++
		case c == ')':
			if ctx.parens > 0 {
				ctx.parens--
			} else if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case strings.HasPrefix(cmd[i:], "<<<"):
			n = 3
		case strings.HasPrefix(cmd[i:], "<<"):
			var h heredoc
			var ok bool
			if h, n, ok = readHeredoc(cmd[i:]); ok {
				pending = append(pending, h)
			}
		case c == '\n' && len(pending) > 0:
			docs, end := pending, skipBodies(cmd, i+1, pending)
			pending = nil
			if end >= 0 {
				out.WriteString(repl(docs, cmd[i:end]))
				i = end
				continue
			}
		}
		n = min(n, len(cmd)-i)
		out.WriteString(cmd[i : i+n])
		i += n
	}
	return out.String()
}

// readHeredoc reads the "<<" operator and its word at the start of s. n is the number of bytes read.
func readHeredoc(s string) (h heredoc, n int, ok bool) {
	n = 2
	if n < len(s) && s[n] == '-' {
		h.indent = true
		n++
	}
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	if n < len(s) && (s[n] == '\'' || s[n] == '"') {
		end := strings.IndexByte(s[n+1:], s[n])
		if end < 0 {
			return h, n, false
		}
		h.end = s[n+1 : n+1+end]
		return h, n + end + 2, h.end != ""
	}
	start := n
	for n < len(s) && strings.IndexByte(" \t\r\n;&|()<>\"'`", s[n]) < 0 {
		n++
	}
	h.end = strings.ReplaceAll(s[start:n], `\`, "")
	return h, n, h.end != ""
}

// skipBodies returns the position of the newline (or the end of cmd) that follows the closing line of the last
// here-document, the first body starting at i. It returns -1 if a closing line is missing.
func skipBodies(cmd string, i int, pending []heredoc) int {
	for _, h := range pending {
		for {
			if i > len(cmd) {
				return -1
			}
			end := strings.IndexByte(cmd[i:], '\n')
			if end < 0 {
				end = len(cmd) - i
			}
			line := cmd[i : i+end]
			i += end + 1
			if h.closes(line) {
				break
			}
		}
	}
	return i - 1
}
