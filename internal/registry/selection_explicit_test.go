package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The address is stated explicitly and cross-checked: a URL, a slug, a number
// and a ref must agree, and a missing field is named rather than guessed.
func TestSelectionAddressIsExplicitAndChecked(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		path := filepath.Join(dir, "issue.selected.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	full := write(`{"selected":true,"repositoryUrl":"https://github.com/ayode-institute/codermerlin.academy-backend","repository":"ayode-institute/codermerlin.academy-backend","issue":8334,"issueRef":"ayode-institute/codermerlin.academy-backend#8334"}`)
	selected, err := ReadSelection(full)
	if err != nil || selected.Number != 8334 || selected.RepositoryURL == "" {
		t.Fatalf("a complete selection = %+v, %v", selected, err)
	}

	// A ref alone is an unambiguous address: the repository name may contain
	// dots, but `owner/repo#N` splits at the only `#` and the first `/`.
	refOnly := write(`{"selected":true,"issue":8334,"issueRef":"ayode-institute/codermerlin.academy-backend#8334"}`)
	if _, err := ReadSelection(refOnly); err != nil {
		t.Fatalf("a ref-only selection was refused: %v", err)
	}

	// Disagreement is two claims, not a typo.
	clash := write(`{"selected":true,"repository":"ayode-institute/other","issue":8334,"issueRef":"ayode-institute/codermerlin.academy-backend#8334"}`)
	if _, err := ReadSelection(clash); err == nil || !strings.Contains(err.Error(), "issueRef") {
		t.Fatalf("a disagreeing selection passed: %v", err)
	}

	badURL := write(`{"selected":true,"repository":"ayode-institute/codermerlin.academy-backend","repositoryUrl":"https://github.com/elsewhere/repo","issue":8334}`)
	if _, err := ReadSelection(badURL); err == nil || !strings.Contains(err.Error(), "repositoryUrl") {
		t.Fatalf("a disagreeing URL passed: %v", err)
	}

	none := write(`{"selected":true,"issue":8334}`)
	if _, err := ReadSelection(none); err == nil || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("a selection with no repository passed: %v", err)
	}
}

// A selection that states the number and omits the address is answered by the
// planning issue when the numbers agree: the run was planned for one issue, and
// the dispatcher's artifact cannot name a different one and still be this run's.
func TestSelectionTakesTheRepositoryFromThePlanningIssue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "issue.selected.json")
	if err := os.WriteFile(path, []byte(`{"selected":true,"issue":4979}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selected, err := ReadSelectionFor(path, "ayode-institute/codermerlin.academy-backend", 4979)
	if err != nil || selected.Number != 4979 || selected.Repository != "ayode-institute/codermerlin.academy-backend" {
		t.Fatalf("a bare selection under its own plan = %+v %v", selected, err)
	}
	if selected.RepositoryURL != "https://github.com/ayode-institute/codermerlin.academy-backend" {
		t.Fatalf("the resolved URL = %q", selected.RepositoryURL)
	}

	// A different number is not this run's issue, and is still refused.
	if _, err := ReadSelectionFor(path, "ayode-institute/codermerlin.academy-backend", 8334); err == nil {
		t.Fatal("a selection naming another issue was resolved from the plan")
	}

	// Without a planning issue there is nothing to fall back on.
	if _, err := ReadSelection(path); err == nil {
		t.Fatal("a bare selection was resolved with no planning address")
	}
}
