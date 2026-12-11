// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package registry addresses an issue's record leaf.
//
// The address is a pure function of the project name and the issue number, and
// this package is its only implementation in the fleet. A writer receives the leaf
// it must write into; it never computes one. Three implementations of one pure
// function are three chances to disagree, and the disagreement would be silent:
// two components writing two leaves for one issue, each internally consistent, and
// the per-issue view showing half the work.
//
// The geometry is a constant. Always four shard levels of two digits, always eight
// digits of padding, no version level. If the geometry ever changes, the leaf name
// is unchanged and the depth identifies the writer, so old leaves stay
// interpretable. An issue number above 99,999,999 is a schema event, and this
// refuses it rather than inventing a path.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ErrAddress reports a leaf that cannot be addressed.
var ErrAddress = errors.New("registry address refused")

// refPattern is the canonical issue form every row carries:
// `owner/repository#number`.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[1-9][0-9]*$`)

// ParseRef reads the canonical `owner/repository#number` form. The repository is
// returned whole; the leaf's project is its final component.
func ParseRef(ref string) (string, int, error) {
	if !refPattern.MatchString(ref) {
		return "", 0, fmt.Errorf("%w: issue %q must be owner/repository#number", ErrAddress, ref)
	}
	hash := strings.LastIndexByte(ref, '#')
	number, err := strconv.Atoi(ref[hash+1:])
	if err != nil || number <= 0 {
		return "", 0, fmt.Errorf("%w: issue %q carries no positive number", ErrAddress, ref)
	}
	return ref[:hash], number, nil
}

// normalizeProject applies the address function's project rule: dots become
// hyphens and the name is lowercased. A canonical issue keeps the repository's
// dots, so the two forms must be normalized before they are compared.
func normalizeProject(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.ReplaceAll(name, ".", "-")
}

// CheckRef proves that a canonical issue names the project and number a leaf
// addresses. The owner is the piece a leaf cannot supply, so a launch that has
// both must state them once and be checked rather than trusted twice.
func CheckRef(ref, project string, number int) error {
	repository, parsed, err := ParseRef(ref)
	if err != nil {
		return err
	}
	if parsed != number {
		return fmt.Errorf("%w: issue %q carries #%d but the leaf addresses #%d", ErrAddress, ref, parsed, number)
	}
	name := repository
	if index := strings.LastIndexByte(repository, '/'); index >= 0 {
		name = repository[index+1:]
	}
	if normalizeProject(name) != normalizeProject(project) {
		return fmt.Errorf("%w: issue %q names repository %q but the leaf's project is %q", ErrAddress, ref, name, project)
	}
	return nil
}

// maxIssue is the largest issue number the eight-digit geometry can name.
const maxIssue = 99_999_999

// leafMode is the only mode a leaf may have: owner only.
const leafMode = 0o700

// Project names a repository in the address: its name, dots replaced by hyphens,
// and nothing else. A name carrying a separator, a parent reference or a character
// that would not survive a path is refused, because an address that can escape its
// root is not an address.
func project(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("%w: the project name is empty", ErrAddress)
	}
	name = strings.ReplaceAll(name, ".", "-")
	for _, r := range name {
		allowed := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'
		if !allowed {
			return "", fmt.Errorf("%w: the project name %q carries %q, which is not an address character", ErrAddress, raw, r)
		}
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return "", fmt.Errorf("%w: the project name %q begins or ends with a hyphen", ErrAddress, raw)
	}
	return name, nil
}

// ProjectName returns the sanitized project name the address uses for a
// repository. The owner is dropped: a leaf is addressed by the repository's
// final component only. The storage layout names the same project, so both
// derive it from this one function.
func ProjectName(repository string) (string, error) {
	name := strings.TrimSpace(repository)
	if index := strings.LastIndexByte(name, '/'); index >= 0 {
		name = name[index+1:]
	}
	return project(name)
}

// Address returns the leaf relative to a registry root:
//
//	<project>/<dd>/<dd>/<dd>/<dd>/<project>-<8 digits>
func Address(projectName string, number int) (string, error) {
	name, err := project(projectName)
	if err != nil {
		return "", err
	}
	if number < 1 || number > maxIssue {
		return "", fmt.Errorf("%w: issue %d is outside 1..%d, which the eight-digit geometry names; a number beyond it is a schema event, not a path", ErrAddress, number, maxIssue)
	}
	digits := fmt.Sprintf("%08d", number)
	parts := []string{name}
	for index := 0; index < 8; index += 2 {
		parts = append(parts, digits[index:index+2])
	}
	parts = append(parts, name+"-"+digits)
	return filepath.Join(parts...), nil
}

// DefaultRoot is where the fleet keeps its registry when nothing else is said:
// $XDG_STATE_HOME/registry, or ~/.local/state/registry. It is a state directory,
// not a configuration directory, because a leaf is the run's own record and not a
// setting somebody shares.
func DefaultRoot() (string, error) {
	if root := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); root != "" {
		if !filepath.IsAbs(root) {
			return "", fmt.Errorf("%w: XDG_STATE_HOME must be absolute: %q", ErrAddress, root)
		}
		return filepath.Join(root, "registry"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: no home directory to place the registry in: %v", ErrAddress, err)
	}
	return filepath.Join(home, ".local", "state", "registry"), nil
}

// Leaf returns the absolute leaf a run writes into.
func Leaf(root, projectName string, number int) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: the registry root must be absolute: %q", ErrAddress, root)
	}
	relative, err := Address(projectName, number)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, relative), nil
}

// Ensure creates the leaf at mode 0700 and is idempotent: two launchers for one
// issue both succeed and neither truncates the other. A leaf that already exists
// with wider access is refused, not repaired — narrowing it would silently change
// the permissions of records somebody else may already be writing, and a repair
// that runs unattended on a shared host is a worse failure than a refusal that
// names the path.
func Ensure(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: a leaf path must be absolute: %q", ErrAddress, path)
	}
	if err := os.MkdirAll(path, leafMode); err != nil {
		return fmt.Errorf("%w: the leaf %s cannot be created: %v", ErrAddress, path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%w: the leaf %s cannot be read back: %v", ErrAddress, path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: the leaf %s is not a directory", ErrAddress, path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return fmt.Errorf("%w: the leaf %s exists with mode %04o; a leaf is %04o", ErrAddress, path, mode, leafMode)
	}
	return nil
}

// SelectionIssue is one issue the plan declared, and whether the step selected it.
type SelectionIssue struct {
	Number   int  `json:"number"`
	Selected bool `json:"selected"`
}

// Selection is the part of an issue-selection artifact this package reads. The
// plan declares its issue set, and the launcher — not a writer — turns it into one
// leaf.
//
// Two shapes are in circulation. The canonical one names the set in `issues`; a
// single-issue decision is also reported flat, as `issue` beside the `selected`
// verdict the state machine's edge reads. Nothing declares the set's encoding to
// the agent, so both name the same fact and both are read. When `issues` is
// present it decides; the flat fields are only the single-issue form.
type Selection struct {
	// The address is stated explicitly: a GitHub repository URL, the slug, the
	// number and the canonical ref. They are cross-checked, never derived from
	// each other silently — the repository name contains dots, and any parser
	// that guesses where it ends is the defect this shape exists to avoid.
	RepositoryURL string           `json:"repositoryUrl"`
	Repository    string           `json:"repository"`
	IssueRef      string           `json:"issueRef"`
	Issues        []SelectionIssue `json:"issues"`
	Issue         int              `json:"issue"`
	Selected      bool             `json:"selected"`
}

// SelectedIssue is the one issue a selection names: the canonical repository
// (`owner/repository`), the project its leaf is addressed by, and the number.
// The owner exists only in the selection; the leaf supplies project and number.
type SelectedIssue struct {
	Repository    string
	RepositoryURL string
	Project       string
	Number        int
}

// ReadSelection parses an issue-selection artifact and returns the one issue the
// run serves, with no planning issue to fall back on. The artifact names the plan's issue set; the dispatcher's `selected`
// verdict is the machine's to route on, not this reader's to interpret. Exactly one
// named issue is the address. More than one selected, or a set of several that
// selects none, is a refusal: one instance serves one issue, and the remedy is a
// single umbrella issue. A set of one that selects none still has an address — the
// run is that issue's, and its abandoned row belongs in that issue's leaf.
func ReadSelection(path string) (SelectedIssue, error) {
	return ReadSelectionFor(path, "", 0)
}

// ReadSelectionFor is ReadSelection with the planning issue as a fallback for an
// address the selection does not state. The dispatcher's artifact names the issue
// number; the run was planned for one issue, and when the two agree the repository
// is not ambiguous — a selection that states the number and omits the repository
// is answered by the plan rather than refused. A different number is still a
// refusal: two issues do not tell this run which one it serves.
func ReadSelectionFor(path, planningRepository string, planningIssue int) (SelectedIssue, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s cannot be read: %v", ErrAddress, path, err)
	}
	var selection Selection
	if err := json.Unmarshal(raw, &selection); err != nil {
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s is not readable JSON: %v", ErrAddress, path, err)
	}
	repository, err := selectionRepository(selection)
	if err != nil {
		flat := selection.Issue
		if flat == 0 && len(selection.Issues) == 1 {
			flat = selection.Issues[0].Number
		}
		if planningRepository != "" && planningIssue > 0 && flat == planningIssue {
			repository = planningRepository
		} else {
			return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s %v", ErrAddress, path, err)
		}
	}
	name := repository
	if index := strings.LastIndex(repository, "/"); index >= 0 {
		name = repository[index+1:]
	}
	issues := selection.Issues
	if len(issues) == 0 && selection.Issue > 0 {
		// A single-issue decision may be reported flat: the dispatcher names
		// `issue` beside the `selected` verdict the state machine's edge reads.
		// One issue named is the same set of one. When the set form is present
		// it decides, so an artifact that carries both is read by `issues`.
		issues = []SelectionIssue{{Number: selection.Issue, Selected: selection.Selected}}
	}
	chosen := make([]int, 0, len(issues))
	selected := make([]int, 0, len(issues))
	for _, issue := range issues {
		chosen = append(chosen, issue.Number)
		if issue.Selected {
			selected = append(selected, issue.Number)
		}
	}
	var number int
	switch {
	case len(selected) > 1:
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s selects %s; one instance serves one issue, so work spanning issues needs a single umbrella issue that covers them", ErrAddress, path, issueList(selected))
	case len(selected) == 1:
		number = selected[0]
	case len(chosen) == 1:
		number = chosen[0]
	case len(chosen) == 0:
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s names no issue; nothing launches without an issue", ErrAddress, path)
	default:
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s names %s and selects none; one instance serves one issue, so work spanning issues needs a single umbrella issue that covers them", ErrAddress, path, issueList(chosen))
	}
	// Whatever was stated is checked against whatever else was stated. A
	// selection that names a URL and a number but disagrees with its own ref is
	// not a selection with a typo; it is two claims, and the run cannot tell
	// which one it serves.
	if ref := strings.TrimSpace(selection.IssueRef); ref != "" {
		want := fmt.Sprintf("%s#%d", repository, number)
		if ref != want {
			return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s states issueRef %q but repository and issue give %q", ErrAddress, path, ref, want)
		}
	}
	url := strings.TrimSpace(selection.RepositoryURL)
	if url == "" {
		url = "https://github.com/" + repository
	}
	if url != "https://github.com/"+repository {
		return SelectedIssue{}, fmt.Errorf("%w: the issue selection %s states repositoryUrl %q but repository is %q", ErrAddress, path, url, repository)
	}
	normalized, err := project(name)
	if err != nil {
		return SelectedIssue{}, err
	}
	if _, err := Address(normalized, number); err != nil {
		return SelectedIssue{}, err
	}
	return SelectedIssue{Repository: repository, RepositoryURL: url, Project: normalized, Number: number}, nil
}

// selectionRepository reads the repository from whichever explicit fact the
// selection carries, and names the fields when none does.
func selectionRepository(selection Selection) (string, error) {
	if repository := strings.TrimSpace(selection.Repository); repository != "" {
		return repository, nil
	}
	if ref := strings.TrimSpace(selection.IssueRef); ref != "" {
		if at := strings.LastIndex(ref, "#"); at > 0 {
			if repository := strings.TrimSpace(ref[:at]); repository != "" {
				return repository, nil
			}
		}
		return "", fmt.Errorf("has an issueRef %q that is not <owner>/<repository>#<number>", ref)
	}
	if url := strings.TrimSpace(selection.RepositoryURL); url != "" {
		const prefix = "https://github.com/"
		if strings.HasPrefix(url, prefix) {
			if repository := strings.Trim(strings.TrimPrefix(url, prefix), "/"); repository != "" {
				return repository, nil
			}
		}
		return "", fmt.Errorf("has a repositoryUrl %q that is not https://github.com/<owner>/<repository>", url)
	}
	return "", fmt.Errorf("names no repository, repositoryUrl or issueRef; state the repository explicitly")
}

// issueList renders numbers as the `#1, #2` form a refusal names them in.
func issueList(numbers []int) string {
	parts := make([]string, 0, len(numbers))
	for _, number := range numbers {
		parts = append(parts, fmt.Sprintf("#%d", number))
	}
	return strings.Join(parts, ", ")
}

// Ref is the canonical `owner/repository#number` form every row names.
func (issue SelectedIssue) Ref() string {
	return fmt.Sprintf("%s#%d", issue.Repository, issue.Number)
}
