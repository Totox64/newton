package runner_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/runner"
)

func parse(t *testing.T, name string) (runner.Result, error) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return runner.ParseStream(f)
}

func TestParseOK(t *testing.T) {
	r, err := parse(t, "ok.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if r.SessionID != "11111111-1111-4111-8111-111111111111" || r.IsError {
		t.Fatalf("%+v", r)
	}
	if r.DurationMS != 5672 || r.CostUSD != 0.00266918 {
		t.Fatalf("%+v", r)
	}
	if r.Usage != (runner.Usage{Input: 4, Output: 115, CacheRead: 34968, CacheCreation: 11308}) {
		t.Fatalf("%+v", r.Usage)
	}
	if r.Quota == nil || r.Quota.Status != "allowed" ||
		r.Quota.FiveHour != (runner.Window{Utilization: 0.05, ResetsAt: 1797810000}) ||
		r.Quota.SevenDay != (runner.Window{Utilization: 0.02, ResetsAt: 1798308000}) {
		t.Fatalf("%+v", r.Quota)
	}
	var s struct{ Status, Section string }
	if json.Unmarshal(r.Structured, &s) != nil || s.Status != "done" || s.Section != "## Besoin\nFiltrer." {
		t.Fatalf("%s", r.Structured)
	}
}

// Review Focus 1 : token invalide ou expiré.
func TestParseNotLoggedIn(t *testing.T) {
	r, err := parse(t, "not-logged-in.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if !r.IsError || r.Text != "Not logged in · Please run /login" || len(r.Structured) != 0 || r.Quota != nil {
		t.Fatalf("%+v", r)
	}
}

// Review Focus 3 : flux coupé avant le résultat.
func TestParseTruncated(t *testing.T) {
	if _, err := parse(t, "truncated.jsonl"); !errors.Is(err, runner.ErrNoResult) {
		t.Fatal(err)
	}
}

func TestParseSkipsGarbage(t *testing.T) {
	in := "pas du json\n\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}` + "\n"
	r, err := runner.ParseStream(strings.NewReader(in))
	if err != nil || r.Text != "ok" || r.SessionID != "s" {
		t.Fatal(r, err)
	}
}

func TestParseResultWithoutFinalNewline(t *testing.T) {
	in := `{"type":"result","is_error":false,"result":"ok","session_id":"s"}`
	if r, err := runner.ParseStream(strings.NewReader(in)); err != nil || r.Text != "ok" {
		t.Fatal(r, err)
	}
}

// Review Focus 5 : ligne de plus de 64 Ko.
func TestParseLongLine(t *testing.T) {
	big := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("a", 1<<20) + `"}]}}`
	in := big + "\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}` + "\n"
	if r, err := runner.ParseStream(strings.NewReader(in)); err != nil || r.Text != "ok" {
		t.Fatal(err)
	}
}

// Review Focus 1 : quota atteint pendant une exécution.
func TestParseQuotaExhausted(t *testing.T) {
	r, err := parse(t, "quota.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if !r.QuotaExhausted() || r.Quota.Type != "five_hour" || r.Quota.ResetsAt != 1797810000 || r.SessionID == "" {
		t.Fatalf("%+v", r.Quota)
	}
	ok, _ := parse(t, "ok.jsonl")
	if ok.QuotaExhausted() || ok.Quota.ResetsAt != 1797810000 || ok.Quota.Type != "five_hour" {
		t.Fatalf("%+v", ok.Quota)
	}
	// Sans événement de quota, le texte du CLI suffit.
	in := `{"type":"result","is_error":true,"result":"You've hit your weekly limit · resets Mon 9am","session_id":"s"}`
	if r, _ := runner.ParseStream(strings.NewReader(in)); !r.QuotaExhausted() {
		t.Fatal("texte non reconnu")
	}
	nl, _ := parse(t, "not-logged-in.jsonl")
	if nl.QuotaExhausted() {
		t.Fatal("une erreur de connexion n'est pas un quota atteint")
	}
	// Un avertissement de quota avec un résultat réussi n'est pas un quota atteint.
	warn := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning"}}` + "\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}`
	if r, _ := runner.ParseStream(strings.NewReader(warn)); r.QuotaExhausted() {
		t.Fatal("avertissement pris pour un quota atteint")
	}
	// Un agent qui parle de limite dans une réponse réussie n'est pas un quota atteint.
	talk := `{"type":"result","is_error":false,"result":"you've hit your limit of patience","session_id":"s"}`
	if r, _ := runner.ParseStream(strings.NewReader(talk)); r.QuotaExhausted() {
		t.Fatal("réponse réussie prise pour un quota atteint")
	}
}

// Une commande d'arrière-plan qui se termine après un premier résultat ouvre un second tour : les tokens de chaque
// tour s'additionnent, le dernier résultat fait foi pour le reste, et le coût, déjà cumulé par le CLI, n'est pas additionné.
func TestParseSeveralResults(t *testing.T) {
	r, err := parse(t, "two-results.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if r.Usage != (runner.Usage{Input: 44, Output: 10999, CacheRead: 1072536, CacheCreation: 63130}) {
		t.Fatalf("%+v", r.Usage)
	}
	if r.CostUSD != 0.4698516 || r.Text != "second tour" || r.IsError {
		t.Fatalf("%+v", r)
	}
	var s struct{ Question string }
	if json.Unmarshal(r.Structured, &s) != nil || s.Question != "second" {
		t.Fatalf("%s", r.Structured)
	}
}
