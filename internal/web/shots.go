package web

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	gmtext "github.com/yuin/goldmark/text"
)

// shotList is one grid of captures of a ticket.
type shotList struct {
	TicketID int64
	Names    []string
}

// splitShots separates the captures the report of the recette cites, by their exact name or by a name with « * »,
// from the others. Each list keeps the order received. When none is cited, all are shown and there are no others.
func splitShots(report string, shots []string) (shown, others []string) {
	// An agent may escape the characters Markdown reads as formatting.
	report = strings.NewReplacer(`\*`, "*", `\_`, "_").Replace(report)
	patterns := citedPatterns(report)
	for _, name := range shots {
		matches := func(p *regexp.Regexp) bool { return p.MatchString(name) }
		if citesName(report, name) || slices.ContainsFunc(patterns, matches) {
			shown = append(shown, name)
		} else {
			others = append(others, name)
		}
	}
	if shown == nil {
		return shots, nil
	}
	return shown, others
}

// citesName reports whether the text holds the name, case included, and not only as a piece of a longer name.
func citesName(text, name string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		i += from
		if startsName(text[:i]) && endsName(text[i+len(name):]) {
			return true
		}
		from = i + 1
	}
}

// startsName reports whether a name may begin after this text. Underscores next to it are formatting.
func startsName(before string) bool {
	r, _ := utf8.DecodeLastRuneInString(strings.TrimRight(before, "_"))
	return !isAlnum(r) && r != '-' && r != '.'
}

// endsName reports whether a name may end before this text: a final dot or dash does not lengthen it.
func endsName(after string) bool {
	after = strings.TrimLeft(after, "_")
	r, size := utf8.DecodeRuneInString(after)
	if r == '-' || r == '.' {
		r, _ = utf8.DecodeRuneInString(after[size:])
	}
	return !isAlnum(r)
}

func isAlnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// nameRun is a run of the characters of a name with « * », as written outside a code span.
var nameRun = regexp.MustCompile(`[\p{L}\p{N}._*-]+`)

// bareExtension matches a pattern that names nothing but an extension.
var bareExtension = regexp.MustCompile(`^\*+\.[\p{L}\p{N}]+$`)

// boundsPattern reports whether a name with « * » may begin after this character: a space, a path separator, a
// table bar or a punctuation that opens or separates.
func boundsPattern(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("/([\"'`|:,;=>«“‘’~", r)
}

// citedPatterns reads the names with « * » of the report: the whole content of an inline code, and every image name
// written anywhere in the text. The latter is read from the raw text, since Markdown takes two « * » for italics.
func citedPatterns(report string) []*regexp.Regexp {
	var patterns []*regexp.Regexp
	add := func(glob string) {
		if !strings.Contains(glob, "*") || strings.IndexFunc(glob, isAlnum) < 0 {
			return
		}
		expr := "^" + strings.ReplaceAll(regexp.QuoteMeta(glob), `\*`, ".*") + "$"
		// The text comes from an agent: a pattern that does not compile is ignored.
		if p, err := regexp.Compile(expr); err == nil {
			patterns = append(patterns, p)
		}
	}
	source := []byte(report)
	var codes []gmtext.Segment
	// The walker never fails.
	ast.Walk(md.Parser().Parse(gmtext.NewReader(source)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && n.Kind() == ast.KindCodeSpan {
			add(codeText(n, source))
			first, ok := n.FirstChild().(*ast.Text)
			last, ok2 := n.LastChild().(*ast.Text)
			if ok && ok2 {
				codes = append(codes, gmtext.NewSegment(first.Segment.Start, last.Segment.Stop))
			}
		}
		return ast.WalkContinue, nil
	})
	for _, at := range nameRun.FindAllStringIndex(report, -1) {
		// A run glued to what precedes it, as in « zzz-{1,2}*.png », is only the end of another name: alone, it
		// would cite captures that the whole name does not match.
		before, _ := utf8.DecodeLastRuneInString(report[:at[0]])
		if at[0] > 0 && !boundsPattern(before) {
			continue
		}
		glob := imagePattern(report[at[0]:at[1]])
		// Inside an inline code, a bare « *.png » after a space is the end of a name such as « bug *.png », which is
		// read whole above: alone, it would cite every capture.
		tail := bareExtension.MatchString(glob) && unicode.IsSpace(before) &&
			slices.ContainsFunc(codes, func(c gmtext.Segment) bool { return c.Start < at[0] && at[0] < c.Stop })
		if glob != "" && !tail {
			add(glob)
		}
	}
	return patterns
}

// imagePattern strips the punctuation and the formatting around a run, and returns it if it is an image name.
func imagePattern(run string) string {
	// A run between « ** » is bold.
	if len(run) > 4 && strings.HasPrefix(run, "**") && strings.HasSuffix(run, "**") {
		run = run[2 : len(run)-2]
	}
	// The end of a sentence and the closing marks of the formatting.
	name := strings.TrimRight(run, ".-_*")
	if !isImage(name) {
		return ""
	}
	// Underscores are formatting only when they surround the name.
	if strings.Contains(run[len(name):], "_") {
		name = strings.TrimLeft(name, "_")
	}
	// Leading « * » before a letter or a digit are bold or italics, not a pattern.
	rest := strings.TrimLeft(name, "*")
	if r, _ := utf8.DecodeRuneInString(rest); isAlnum(r) {
		name = rest
	}
	return name
}
