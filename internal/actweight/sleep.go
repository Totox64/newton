package actweight

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Sleep says how a command uses « sleep ».
type Sleep int

const (
	// SleepNone: no « sleep » is executed, or the syntax could not be read to the end.
	SleepNone Sleep = iota
	// SleepAlone: every executed command is a « sleep ».
	SleepAlone
	// SleepMixed: « sleep » and at least one other command are executed.
	SleepMixed
)

// SleepUse classifies a Bash command. It only reads the command text: a « sleep » hidden in a script, a make target,
// « xargs », « find -exec », « docker exec », « ssh » or a heredoc fed to a shell is not seen.
//
// It is separate from segments, whose result is the learned weights' key and must not change.
func SleepUse(cmd string) Sleep {
	p := &sleepScanner{src: cmd}
	p.list(0)
	switch {
	case p.broken || p.sleeps == 0:
		return SleepNone
	case p.others == 0:
		return SleepAlone
	}
	return SleepMixed
}

// maxNesting bounds the recursion on nested subshells, substitutions and « sh -c » texts.
const maxNesting = 100

// sleepScanner reads a command once, from left to right, and counts the commands it executes.
type sleepScanner struct {
	src            string
	pos            int
	depth          int
	sleeps, others int
	broken         bool // incomplete syntax: nothing can be concluded
	heredocs       []pendingDoc
}

type pendingDoc struct {
	delim     string
	stripTabs bool
}

type shellWord struct {
	text   string // value without quotes, substitutions left out
	quoted bool   // a quoted word is never a keyword
}

func (p *sleepScanner) peek(offset int) byte {
	if p.pos+offset < len(p.src) {
		return p.src[p.pos+offset]
	}
	return 0
}

func (p *sleepScanner) has(prefix string) bool { return strings.HasPrefix(p.src[p.pos:], prefix) }

func (p *sleepScanner) fail() {
	p.broken = true
	p.pos = len(p.src)
}

var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[^\]]*\])?\+?=`)
	// keywords may precede a command: they are skipped.
	keywords = map[string]bool{"if": true, "then": true, "elif": true, "else": true, "while": true, "until": true,
		"do": true, "done": true, "fi": true, "esac": true, "!": true, "{": true, "}": true, "time": true}
)

// list reads commands until end (')' or '`'), or until the end of the text when end is 0.
func (p *sleepScanner) list(end byte) {
	if p.depth++; p.depth > maxNesting {
		p.fail()
	}
	defer func() { p.depth-- }()
	var words []shellWord
	cases := 0
	flush := func() {
		p.command(words)
		words = nil
	}
	// inTest: inside « [[ … ]] », operators and parentheses do not separate commands.
	inTest := func() bool { return len(words) > 0 && words[0].text == "[[" && words[len(words)-1].text != "]]" }
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			p.pos++
		case c == '\\' && p.peek(1) == '\n':
			p.pos += 2
		case c == '#':
			p.comment(end)
		case c == end:
			p.pos++
			flush()
			return
		case inTest() && strings.IndexByte("\n&|()<>", c) >= 0:
			p.pos++
		case c == '\n':
			p.pos++
			flush()
			p.bodies()
		case c == ';':
			flush()
			p.pos++
			clause := false
			for p.peek(0) == ';' || p.peek(0) == '&' {
				p.pos++
				clause = true
			}
			if clause && cases > 0 && !p.casePattern() {
				cases--
			}
		case (c == '<' || c == '>') && p.peek(1) != '(':
			p.redirect()
		case c == '&' && p.peek(1) == '>':
			p.pos++
		case c == '&' || c == '|':
			flush()
			p.pos++
			if n := p.peek(0); n == '&' || n == '|' {
				p.pos++
			}
		case c == '(':
			if (len(words) == 0 || words[0].text == "for") && p.arithmetic(p.pos) {
				continue
			}
			flush()
			p.pos++
			p.list(')')
		case c == ')':
			p.fail()
		default:
			w := p.word(end)
			if (p.peek(0) == '<' || p.peek(0) == '>') && !w.quoted && isNumber(w.text) {
				continue // file descriptor of a redirection
			}
			if len(words) == 0 && !w.quoted {
				if w.text == "esac" && cases > 0 {
					cases--
				}
				if keywords[w.text] {
					if w.text == "time" {
						p.skipWord("-p")
					}
					continue
				}
				if assignment.MatchString(w.text) {
					if strings.HasSuffix(w.text, "=") && p.peek(0) == '(' {
						p.array()
					}
					continue
				}
			}
			words = append(words, w)
			if len(words) > 2 && words[0].text == "case" && w.text == "in" && !w.quoted {
				words = nil
				if p.casePattern() {
					cases++
				}
			}
		}
	}
	if end != 0 {
		p.fail()
		return
	}
	flush()
}

func isNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func (p *sleepScanner) comment(end byte) {
	for p.pos < len(p.src) && p.src[p.pos] != '\n' && !(end == '`' && p.src[p.pos] == '`') {
		p.pos++
	}
}

// blanks skips spaces, newlines and comments.
func (p *sleepScanner) blanks() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r':
			p.pos++
		case '\n':
			p.pos++
			p.bodies()
		case '#':
			p.comment(0)
		default:
			return
		}
	}
}

// skipWord consumes the next word of the line if it is exactly s.
func (p *sleepScanner) skipWord(s string) {
	rest := strings.TrimLeft(p.src[p.pos:], " \t")
	if after, ok := strings.CutPrefix(rest, s); ok && (after == "" || strings.IndexByte(" \t\n;", after[0]) >= 0) {
		p.pos = len(p.src) - len(after)
	}
}

// casePattern consumes a « case » pattern up to its « ) ». It returns false on « esac », which ends the « case ».
func (p *sleepScanner) casePattern() bool {
	p.blanks()
	if p.has("(") {
		p.pos++
	}
	for first := true; ; first = false {
		p.blanks()
		switch c := p.peek(0); {
		case c == ')':
			p.pos++
			return true
		case c == '|':
			p.pos++
		case c == 0 || strings.IndexByte(";&<>(", c) >= 0:
			p.fail()
			return false
		default:
			if w := p.word(0); first && !w.quoted && w.text == "esac" {
				return false
			}
		}
	}
}

// word reads one word; its substitutions are analysed on the way.
func (p *sleepScanner) word(end byte) shellWord {
	var b strings.Builder
	var w shellWord
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case (c == '<' || c == '>') && p.peek(1) == '(':
			p.pos += 2
			p.list(')')
		case strings.IndexByte(" \t\r\n;&|()<>", c) >= 0 || (c == '`' && end == '`'):
			w.text = b.String()
			return w
		case c == '\\':
			p.pos++
			if p.pos < len(p.src) {
				if p.src[p.pos] != '\n' {
					b.WriteByte(p.src[p.pos])
					w.quoted = true
				}
				p.pos++
			}
		case c == '\'':
			n := strings.IndexByte(p.src[p.pos+1:], '\'')
			if n < 0 {
				p.fail()
				break
			}
			b.WriteString(p.src[p.pos+1 : p.pos+1+n])
			p.pos += n + 2
			w.quoted = true
		case c == '"':
			p.doubleQuoted(&b)
			w.quoted = true
		case c == '$' && p.peek(1) == '\'':
			p.ansiQuoted(&b)
			w.quoted = true
		case c == '$' || c == '`':
			p.expansion(&b)
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	w.text = b.String()
	return w
}

func (p *sleepScanner) doubleQuoted(b *strings.Builder) {
	for p.pos++; p.pos < len(p.src); {
		switch c := p.src[p.pos]; c {
		case '"':
			p.pos++
			return
		case '\\':
			if n := p.peek(1); n != 0 && strings.IndexByte("$`\"\\\n", n) >= 0 {
				if n != '\n' {
					b.WriteByte(n)
				}
				p.pos += 2
				continue
			}
			b.WriteByte(c)
			p.pos++
		case '$', '`':
			p.expansion(b)
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	p.fail()
}

// ansiQuoted reads $'…'.
func (p *sleepScanner) ansiQuoted(b *strings.Builder) {
	for p.pos += 2; p.pos < len(p.src); p.pos++ {
		switch c := p.src[p.pos]; c {
		case '\'':
			p.pos++
			return
		case '\\':
			p.pos++
			if p.pos < len(p.src) {
				b.WriteByte(p.src[p.pos])
			}
		default:
			b.WriteByte(c)
		}
	}
	p.fail()
}

// expansion reads what starts with « $ » or « ` »: substitutions are analysed, the rest is kept or skipped.
func (p *sleepScanner) expansion(b *strings.Builder) {
	switch {
	case p.has("`"):
		p.pos++
		p.list('`')
	case p.has("$((") && p.arithmetic(p.pos+1):
	case p.has("$("):
		p.pos += 2
		p.list(')')
	case p.has("${"):
		p.parameter()
	default:
		b.WriteByte('$')
		p.pos++
	}
}

// parameter reads ${…}, including the substitutions of its default value.
func (p *sleepScanner) parameter() {
	if p.depth++; p.depth > maxNesting {
		p.fail()
	}
	defer func() { p.depth-- }()
	var ignored strings.Builder
	for p.pos += 2; p.pos < len(p.src); {
		switch p.src[p.pos] {
		case '}':
			p.pos++
			return
		case '\\':
			p.pos += 2
		case '"':
			p.doubleQuoted(&ignored)
		case '$', '`':
			p.expansion(&ignored)
		default:
			p.pos++
		}
	}
	p.fail()
}

// arithmetic skips « (( … )) » starting at from. It returns false, without moving, if this is not arithmetic
// (two nested subshells, for instance).
func (p *sleepScanner) arithmetic(from int) bool {
	if !strings.HasPrefix(p.src[from:], "((") {
		return false
	}
	open := 0
	for i := from + 2; i < len(p.src); i++ {
		switch p.src[i] {
		case '(':
			open++
		case ')':
			if open > 0 {
				open--
				continue
			}
			if i+1 < len(p.src) && p.src[i+1] == ')' {
				p.pos = i + 2
				return true
			}
			return false
		}
	}
	return false
}

// array reads the content of « A=( … ) »: its words are not commands.
func (p *sleepScanner) array() {
	for p.pos++; ; {
		p.blanks()
		switch c := p.peek(0); {
		case c == ')':
			p.pos++
			return
		case c == 0 || strings.IndexByte(";&|(", c) >= 0:
			p.fail()
			return
		case (c == '<' || c == '>') && p.peek(1) != '(':
			p.fail()
			return
		default:
			p.word(0)
		}
	}
}

// redirect consumes a redirection operator and its target; a heredoc body is read at the next newline.
func (p *sleepScanner) redirect() {
	isHeredoc := p.has("<<") && !p.has("<<<")
	stripTabs := p.has("<<-")
	for p.pos < len(p.src) && strings.IndexByte("<>&|", p.src[p.pos]) >= 0 && !p.has("<(") && !p.has(">(") {
		p.pos++
	}
	if isHeredoc && stripTabs {
		p.pos++
	}
	for p.peek(0) == ' ' || p.peek(0) == '\t' {
		p.pos++
	}
	target := p.word(0)
	if isHeredoc {
		p.heredocs = append(p.heredocs, pendingDoc{delim: target.text, stripTabs: stripTabs})
	}
}

// bodies skips the bodies of the pending heredocs: they are data.
func (p *sleepScanner) bodies() {
	for _, h := range p.heredocs {
		for p.pos < len(p.src) {
			line := p.src[p.pos:]
			if n := strings.IndexByte(line, '\n'); n >= 0 {
				line = line[:n]
				p.pos += n + 1
			} else {
				p.pos = len(p.src)
			}
			if h.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				break
			}
		}
	}
	p.heredocs = nil
}

// launcher is a program that runs the command given in its arguments.
type launcher struct {
	valued  string   // short options followed by a value
	long    []string // long options followed by a value
	operand int      // arguments before the command (the duration of « timeout »)
}

var launchers = map[string]launcher{
	"timeout": {valued: "sk", long: []string{"--signal", "--kill-after"}, operand: 1},
	"env":     {valued: "uC", long: []string{"--unset", "--chdir"}},
	"nohup":   {},
	"setsid":  {},
	"command": {},
	"exec":    {valued: "a"},
	"nice":    {valued: "n", long: []string{"--adjustment"}},
	"ionice":  {valued: "cnp", long: []string{"--class", "--classdata", "--pid"}},
	"stdbuf":  {valued: "ioe", long: []string{"--input", "--output", "--error"}},
	"sudo":    {valued: "ughpCrtUD", long: []string{"--user", "--group", "--host", "--prompt", "--chdir"}},
}

// command counts one simple command, then looks into what it launches.
func (p *sleepScanner) command(words []shellWord) {
	if len(words) == 0 {
		return
	}
	switch words[0].text {
	case "for", "select", "case", "function": // headers, not commands
		return
	}
	name, args := path.Base(words[0].text), words[1:]
	if name == "sleep" {
		p.sleeps++
		return
	}
	p.others++
	switch name {
	case "sh", "bash", "dash", "zsh", "ksh":
		script := false
		for i := 0; i < len(args); i++ {
			a := args[i].text
			if len(a) < 2 || (a[0] != '-' && a[0] != '+') {
				if script {
					p.nested(a)
				}
				return
			}
			if a[1] != '-' {
				script = script || strings.Contains(a, "c")
				if last := a[len(a)-1]; last == 'o' || last == 'O' {
					i++
				}
			}
		}
	case "eval":
		texts := make([]string, len(args))
		for i, a := range args {
			texts[i] = a.text
		}
		p.nested(strings.Join(texts, " "))
	default:
		if l, ok := launchers[name]; ok {
			p.launched(name, l, args)
		}
	}
}

// launched skips the options of a launcher and analyses the command it runs.
func (p *sleepScanner) launched(name string, l launcher, args []shellWord) {
	i := 0
	for ; i < len(args); i++ {
		a := args[i].text
		if a == "--" {
			i++
			break
		}
		if len(a) < 2 || a[0] != '-' {
			break
		}
		if a[1] == '-' {
			if slices.Contains(l.long, a) {
				i++
			}
			continue
		}
		if name == "command" && strings.ContainsAny(a, "vV") {
			return // only describes the command
		}
		// In a cluster, the first option taking a value takes the rest of the word, or the next one.
		if n := strings.IndexAny(a[1:], l.valued); n >= 0 && n == len(a)-2 {
			i++
		}
	}
	i += l.operand
	for i < len(args) && (name == "env" || name == "sudo") && assignment.MatchString(args[i].text) {
		i++
	}
	if i >= len(args) {
		return
	}
	if p.depth++; p.depth > maxNesting {
		p.fail()
	} else {
		p.command(args[i:])
	}
	p.depth--
}

// nested analyses a text given to a shell.
func (p *sleepScanner) nested(text string) {
	sub := &sleepScanner{src: text, depth: p.depth + 1}
	if sub.depth > maxNesting {
		p.fail()
		return
	}
	sub.list(0)
	p.sleeps += sub.sleeps
	p.others += sub.others
	p.broken = p.broken || sub.broken
}
