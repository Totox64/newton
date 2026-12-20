package guard_test

import (
	"slices"
	"testing"

	"newton/internal/gitops"
	"newton/internal/guard"
)

func TestCIFiles(t *testing.T) {
	got := guard.CIFiles([]gitops.Change{
		{Status: 'M', Path: ".github/workflows/ci.yml"},
		{Status: 'A', Path: "ci/.gitlab-ci.yml"},
		{Status: 'D', Path: "Jenkinsfile"},
		{Status: 'R', Path: "build/config.yml", OldPath: ".circleci/config.yml"},
		{Status: 'M', Path: "src/workflows.go"},
		{Status: 'M', Path: ".github/CODEOWNERS"},
		{Status: 'A', Path: ".github/actions/setup/action.yml"},
		{Status: 'M', Path: ".github/workflows/ci.yml"},
	})
	want := []string{".circleci/config.yml", ".github/actions/setup/action.yml", ".github/workflows/ci.yml", "Jenkinsfile", "ci/.gitlab-ci.yml"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if got := guard.CIFiles(nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestTouchedTests(t *testing.T) {
	got := guard.TouchedTests([]gitops.Change{
		{Status: 'M', Path: "a_test.go"},
		{Status: 'D', Path: "tests/x.py"},
		{Status: 'R', Path: "web/c.spec.ts", OldPath: "web/b.spec.ts"},
		{Status: 'A', Path: "src/test_util.py"},
		{Status: 'M', Path: "src/main.go"},
		{Status: 'M', Path: "src/Foo/BarTest.java"},
		{Status: 'T', Path: "lib/__tests__/z.js"},
		{Status: 'M', Path: "spec/models/user_spec.rb"},
		{Status: 'M', Path: "src/contest.go"},
	})
	want := []string{"a_test.go", "lib/__tests__/z.js", "spec/models/user_spec.rb", "src/Foo/BarTest.java", "tests/x.py", "web/b.spec.ts"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
