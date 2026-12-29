package issue

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBranchSlugMatchesScript(t *testing.T) {
	cases := []struct {
		title string
		label bool
		want  string
	}{
		{"[BUG] Fix foo: bar baz", false, "fix/fix-foo-bar-baz-42"},
		{"[FEATURE] Add a really long title with many words here", true, "feat/add-a-really-long-title-42"},
		{"", false, "fix/-42"},
		{"---", false, "fix/-42"},
		{"MiXeD CASE / punctuation!", false, "fix/mixed-case-punctuation-42"},
	}
	for _, tc := range cases {
		var labels []string
		if tc.label {
			labels = []string{"enhancement"}
		}
		got := BranchName(Issue{Number: "42", Title: tc.title, Labels: labels}, []string{"kind/feature", "enhancement"})
		if got != tc.want {
			t.Errorf("title %q labels %v: got %q, want %q", tc.title, labels, got, tc.want)
		}
	}
}

func TestBranchFeatureLabel(t *testing.T) {
	got := BranchName(Issue{Number: "7", Title: "Add thing", Labels: []string{"kind/feature"}}, []string{"kind/feature", "enhancement"})
	if got != "feat/add-thing-7" {
		t.Fatalf("got %q", got)
	}
	got = BranchName(Issue{Number: "7", Title: "Add thing", Labels: []string{"bug"}}, []string{"kind/feature", "enhancement"})
	if got != "fix/add-thing-7" {
		t.Fatalf("got %q", got)
	}
}

func TestBranchExistingLabelCaseSensitive(t *testing.T) {
	got := BranchName(Issue{Number: "7", Title: "Add thing", Labels: []string{"Enhancement"}}, []string{"enhancement"})
	if got != "fix/add-thing-7" {
		t.Fatalf("got %q", got)
	}
}

func TestParseGitHubRemote(t *testing.T) {
	cases := map[string]string{
		"git@github.com:defilan/issue-worktree.git":       "defilan/issue-worktree",
		"ssh://git@github.com/defilan/issue-worktree.git": "defilan/issue-worktree",
		"https://github.com/defilan/issue-worktree":       "defilan/issue-worktree",
		"https://github.com/defilan/issue-worktree.git":   "defilan/issue-worktree",
		"http://github.com/defilan/issue-worktree/":       "defilan/issue-worktree",
		"https://github.com/Defilan/Issue-Worktree.git":   "Defilan/Issue-Worktree",
	}
	for raw, want := range cases {
		if got, ok := ParseGitHubRemote(raw); !ok || got != want {
			t.Errorf("ParseGitHubRemote(%q) = %q, %v; want %q, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "https://gitlab.com/a/b", "git@github.com:a/b/c.git", "git@github.com:a.git", "https://github.com/a b/c"} {
		if got, ok := ParseGitHubRemote(raw); ok {
			t.Errorf("ParseGitHubRemote(%q) = %q, true; want false", raw, got)
		}
	}
}

func TestViewUsesReadOnlyGhCommand(t *testing.T) {
	bin := t.TempDir()
	argsFile := filepath.Join(bin, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$GH_ARGS\"\nprintf '%s' '{\"title\":\"Fix bug\",\"state\":\"OPEN\",\"labels\":[{\"name\":\"kind/feature\"}]}'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_ARGS", argsFile)
	got, err := View(context.Background(), "defilan/demo", "12")
	if err != nil {
		t.Fatal(err)
	}
	want := Issue{Number: "12", Title: "Fix bug", State: "OPEN", Labels: []string{"kind/feature"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	wantArgs := []string{"issue", "view", "12", "--repo", "defilan/demo", "--json", "title,labels,state"}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("gh args = %#v, want %#v", args, wantArgs)
	}
}

func TestViewReportsGhFailure(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'not found' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := View(context.Background(), "defilan/demo", "12"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v", err)
	}
}
