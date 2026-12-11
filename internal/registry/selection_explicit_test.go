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
