package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaultsAndExpansion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	path := writeConfig(t, `
repos:
  demo:
    path: ~/code/demo
agents:
  opencode:
    tui: ["opencode"]
    session_pattern: '"sessionID":"(ses_[^"]+)"'
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	repo := cfg.Repos["demo"]
	if repo.Path != filepath.Join(home, "code", "demo") {
		t.Fatalf("path = %q", repo.Path)
	}
	if repo.Remote != "origin" || repo.Base != "main" {
		t.Fatalf("remote/base = %q/%q", repo.Remote, repo.Base)
	}
	if repo.WorktreeRoot != filepath.Join(home, "code") {
		t.Fatalf("worktree_root = %q", repo.WorktreeRoot)
	}
	if repo.WorktreePrefix != "demo-wt-" {
		t.Fatalf("worktree_prefix = %q", repo.WorktreePrefix)
	}
	if repo.DefaultMode != "none" {
		t.Fatalf("default_mode = %q", repo.DefaultMode)
	}
	wantLabels := []string{"kind/feature", "enhancement"}
	if !reflect.DeepEqual(repo.FeatureLabels, wantLabels) {
		t.Fatalf("feature_labels = %#v", repo.FeatureLabels)
	}
	if cfg.StateDir != filepath.Join(home, ".local", "state", "issue-worktree") {
		t.Fatalf("state_dir = %q", cfg.StateDir)
	}
	if cfg.Agents["opencode"].SessionRegexp() == nil {
		t.Fatal("session regexp not compiled")
	}
}

func TestLoadExplicitValues(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := writeConfig(t, `
state_dir: state
repos:
  demo:
    path: repo
    remote: upstream
    base: trunk
    worktree_root: trees
    worktree_prefix: wt-
    shared_bin: shared
    exclude: ["/bin"]
    feature_labels: []
    repository: defilan/demo
    agent: opencode
    default_mode: auto
agents:
  opencode:
    auto: ["opencode", "run", "{prompt}"]
    env_unset: ["OPENCODE_CONFIG"]
    prompt: "Plan #{issue}"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(path)
	repo := cfg.Repos["demo"]
	if cfg.StateDir != filepath.Join(base, "state") {
		t.Fatalf("state_dir = %q", cfg.StateDir)
	}
	if repo.Path != filepath.Join(base, "repo") || repo.WorktreeRoot != filepath.Join(base, "trees") || repo.SharedBin != filepath.Join(base, "shared") {
		t.Fatalf("paths = %#v", repo)
	}
	if repo.Remote != "upstream" || repo.Base != "trunk" || repo.WorktreePrefix != "wt-" || repo.Repository != "defilan/demo" {
		t.Fatalf("repo = %#v", repo)
	}
	if len(repo.FeatureLabels) != 0 {
		t.Fatalf("feature_labels = %#v", repo.FeatureLabels)
	}
	if repo.DefaultMode != "auto" || repo.Agent != "opencode" {
		t.Fatalf("mode/agent = %q/%q", repo.DefaultMode, repo.Agent)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := writeConfig(t, `
repos:
  demo:
    path: /tmp/demo
    unknown: true
`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsInvalidConfigs(t *testing.T) {
	cases := map[string]string{
		"no repos": `
agents: {}
`,
		"bad name": `
repos:
  "bad/name":
    path: /tmp/demo
`,
		"missing path": `
repos:
  demo: {}
`,
		"bad mode": `
repos:
  demo:
    path: /tmp/demo
    default_mode: remote
`,
		"mode needs agent": `
repos:
  demo:
    path: /tmp/demo
    default_mode: auto
`,
		"unknown agent": `
repos:
  demo:
    path: /tmp/demo
    agent: missing
`,
		"bad session regex": `
agents:
  opencode:
    session_pattern: "("
repos:
  demo:
    path: /tmp/demo
`,
		"session regex without group": `
agents:
  opencode:
    session_pattern: "ses_"
repos:
  demo:
    path: /tmp/demo
`,
		"bad env name": `
agents:
  opencode:
    env_unset: ["A=B"]
repos:
  demo:
    path: /tmp/demo
`,
		"bad repository": `
repos:
  demo:
    path: /tmp/demo
    repository: not-a-slug
`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, content)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestExampleConfigLoads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	cfg, err := Load(filepath.Join("..", "..", "examples", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	repo, ok := cfg.Repos["example"]
	if !ok {
		t.Fatal("example repo missing")
	}
	if repo.Agent != "opencode" {
		t.Fatalf("agent = %q", repo.Agent)
	}
	if _, ok := cfg.Agents["opencode"]; !ok {
		t.Fatal("opencode agent missing")
	}
}
