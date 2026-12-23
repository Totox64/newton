package runner_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"newton/internal/runner"
)

// Stream lines in the form the CLI writes them.
const initLine = `{"type":"system","subtype":"init","session_id":"s"}`

func usageJSON(in, out, read, created int) string {
	return fmt.Sprintf(`{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}`, in, out, read, created)
}

func assistant(id string, in, out, read, created int) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":%q,"usage":%s}}`, id, usageJSON(in, out, read, created))
}

func resultLine(cost float64, in, out, read, created int) string {
	return fmt.Sprintf(`{"type":"result","is_error":false,"result":"ok","session_id":"s","total_cost_usd":%g,"usage":%s}`, cost, usageJSON(in, out, read, created))
}

func parseLines(lines ...string) (runner.Result, error) {
	return runner.ParseStream(strings.NewReader(strings.Join(lines, "\n") + "\n"))
}

// partialStream returns the lines of a sample stream with partial messages, trimmed by hand from the output of
// the CLI run against a fake API: it is not a recording of the real API.
func partialStream(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/partial-messages.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestParseCutStreamKeepsTokens(t *testing.T) {
	all := partialStream(t)
	for name, c := range map[string]struct {
		lines []string
		want  runner.Usage
	}{
		"before any result":     {[]string{initLine, assistant("a", 10, 20, 300, 40)}, runner.Usage{Input: 10, Output: 20, CacheRead: 300, CacheCreation: 40}},
		"two messages":          {[]string{assistant("a", 10, 20, 300, 40), assistant("b", 1, 2, 3, 4)}, runner.Usage{Input: 11, Output: 22, CacheRead: 303, CacheCreation: 44}},
		"same message repeated": {[]string{assistant("a", 10, 20, 300, 40), assistant("a", 10, 20, 300, 40)}, runner.Usage{Input: 10, Output: 20, CacheRead: 300, CacheCreation: 40}},
		"growing counters":      {[]string{assistant("a", 10, 1, 300, 40), assistant("a", 10, 25, 300, 40), assistant("a", 10, 5, 300, 40)}, runner.Usage{Input: 10, Output: 25, CacheRead: 300, CacheCreation: 40}},
		"after one result": {[]string{initLine, assistant("a", 10, 20, 0, 0), resultLine(0.35, 10, 20, 0, 0), initLine, assistant("b", 7, 8, 0, 0)},
			runner.Usage{Input: 17, Output: 28}},
		"after two results": {[]string{assistant("a", 10, 20, 0, 0), resultLine(0.35, 10, 20, 0, 0), assistant("b", 7, 8, 0, 0), resultLine(0.4, 7, 8, 0, 0), assistant("c", 1, 2, 0, 0)},
			runner.Usage{Input: 18, Output: 30}},
		"covered message again": {[]string{assistant("a", 10, 20, 0, 0), resultLine(0.35, 10, 20, 0, 0), assistant("a", 10, 20, 0, 0)},
			runner.Usage{Input: 10, Output: 20}},
		// The final output count only comes with message_delta.
		"partial messages, cut in the second message": {all[:8], runner.Usage{Input: 17, Output: 201, CacheRead: 800, CacheCreation: 100}},
		"partial messages, all deltas":                {all[:9], runner.Usage{Input: 17, Output: 280, CacheRead: 800, CacheCreation: 100}},
		"only a message_start":                        {all[:2], runner.Usage{Input: 10, Output: 1, CacheRead: 300, CacheCreation: 40}},
		// A sub-agent's messages are interleaved with the main one.
		"delta of a sub-agent": {[]string{
			`{"type":"stream_event","event":{"type":"message_start","message":{"id":"a","usage":` + usageJSON(1, 1, 0, 0) + `}}}`,
			`{"type":"stream_event","parent_tool_use_id":"t","event":{"type":"message_start","message":{"id":"b","usage":` + usageJSON(2, 1, 0, 0) + `}}}`,
			`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":50}}}`,
			`{"type":"stream_event","parent_tool_use_id":"t","event":{"type":"message_delta","usage":{"output_tokens":7}}}`,
		}, runner.Usage{Input: 3, Output: 57}},
	} {
		r, _ := parseLines(c.lines...)
		if r.Usage != c.want {
			t.Errorf("%s: %+v, want %+v", name, r.Usage, c.want)
		}
	}
}

// A complete stream keeps exactly the figures of its results.
func TestParseCompleteStreamUnchanged(t *testing.T) {
	r, err := parse(t, "partial-messages.jsonl")
	if err != nil || r.CostUSD != 0.0001622 || r.Usage != (runner.Usage{Input: 17, Output: 280, CacheRead: 800, CacheCreation: 100}) {
		t.Fatalf("%+v %v", r, err)
	}
}

// Without this option the CLI only reports a provisional output count for each message.
func TestCommandAsksForPartialMessages(t *testing.T) {
	a := runner.Command(t.Context(), spec, nil).Args
	if !slices.Contains(a, "--include-partial-messages") {
		t.Fatalf("%q", a)
	}
}
