package testmode_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/testmode"
)

func TestPrepareWritesScenario(t *testing.T) {
	data := t.TempDir()
	dir, err := testmode.Prepare(data)
	if err != nil || dir != filepath.Join(data, "scenario") {
		t.Fatal(dir, err)
	}
	for _, a := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur"} {
		f, err := os.Open(filepath.Join(dir, a+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		var last struct {
			Type       string `json:"type"`
			Structured struct {
				Status, Section, Verdict string
			} `json:"structured_output"`
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			json.Unmarshal(sc.Bytes(), &last)
		}
		f.Close()
		if last.Type != "result" || last.Structured.Status != "done" || last.Structured.Section == "" {
			t.Errorf("%s : %+v", a, last)
		}
		if (a == "relecteur" || a == "testeur") && last.Structured.Verdict != "ok" {
			t.Errorf("%s sans verdict", a)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "developpeur.sh")); err != nil {
		t.Fatal(err)
	}
	// Une seconde préparation remplace le scénario sans erreur.
	if _, err := testmode.Prepare(data); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareWritesErgonomieScenario(t *testing.T) {
	dir, err := testmode.Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(dir, "auditeur.ergonomie.sh"))
	if err != nil || !strings.Contains(string(script), "newton navigateur") {
		t.Fatal(string(script), err)
	}
	result, err := os.ReadFile(filepath.Join(dir, "auditeur.ergonomie.jsonl"))
	if err != nil || !strings.Contains(string(result), `"capture": "ergonomie.png"`) {
		t.Fatal(string(result), err)
	}
}
