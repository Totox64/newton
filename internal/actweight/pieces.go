package actweight

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var wordPattern = regexp.MustCompile(`[A-Za-z0-9_]+`)

// pieces returns the pieces of a command run in workdir, each one estimated on its own: the weighed commands it
// chains, without the text of its here-documents, each kept once. A piece made of « sleep » only is dropped when the
// command has another one: it would otherwise take the measure of the command it waits for.
func pieces(cmd, workdir string) []string {
	if SleepUse(cmd) == SleepAlone {
		return nil
	}
	var all, awake []string
	for _, s := range dropUnweighed(segments(replaceDir(stripHeredocs(cmd), workdir), true)) {
		if program(s) == "" || slices.Contains(all, s) {
			continue
		}
		all = append(all, s)
		if SleepUse(s) != SleepAlone {
			awake = append(awake, s)
		}
	}
	if len(awake) > 0 {
		return awake
	}
	return all
}

// program is the base name of the first word of a piece, leading assignments skipped. It is empty for a piece made of
// assignments only, which runs nothing.
func program(piece string) string {
	for _, w := range strings.Fields(piece) {
		if !plainAssignment.MatchString(w) {
			return path.Base(w)
		}
	}
	return ""
}

// words returns the words of a piece, each one once, in order of appearance.
func words(piece string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range wordPattern.FindAllString(piece, -1) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}
