package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCLI(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestCLIVersion(t *testing.T) {
	code, out, errOut := runCLI("version")
	if code != 0 || !strings.Contains(out, "issue-worktree") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCLIUsageErrors(t *testing.T) {
	cases := [][]string{
		{"open"},
		{"open", "abc", "--repo", "demo"},
		{"open", "1", "--repo", "demo", "--tui", "--auto"},
		{"status", "1"},
		{"open", "1", "--repo", "demo", "--unknown"},
		{"unknown"},
	}
	for _, args := range cases {
		code, _, _ := runCLI(args...)
		if code != 2 {
			t.Errorf("args %v: code = %d, want 2", args, code)
		}
	}
}

func TestCLIConfigError(t *testing.T) {
	code, _, errOut := runCLI("open", "1", "--repo", "demo", "--no-launch", "--config", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != 2 || errOut == "" {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
}

func buildBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "issue-worktree")
	cmd := exec.Command("go", "build", "-o", path, "./cmd/issue-worktree")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v: %s", err, out)
	}
	return path
}

func runGitCLI(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
}

func setupE2E(t *testing.T) (bin, configPath, repoDir, root string) {
	t.Helper()
	bin = buildBinary(t)
	base := t.TempDir()
	repoDir = filepath.Join(base, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCLI(t, repoDir, "init", "-b", "main")
	runGitCLI(t, repoDir, "config", "user.name", "Test")
	runGitCLI(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCLI(t, repoDir, "add", "README.md")
	if err := os.MkdirAll(filepath.Join(repoDir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	agentScript := filepath.Join(repoDir, "tools", "agent.sh")
	if err := os.WriteFile(agentScript, []byte("#!/bin/sh\npwd\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCLI(t, repoDir, "add", "tools/agent.sh")
	runGitCLI(t, repoDir, "commit", "-m", "initial")
	remote := filepath.Join(base, "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCLI(t, remote, "init", "--bare")
	runGitCLI(t, repoDir, "remote", "add", "upstream", remote)
	runGitCLI(t, repoDir, "push", "-q", "upstream", "main")
	root = filepath.Join(base, "trees")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(base, "state")
	configPath = filepath.Join(base, "config.yaml")
	content := `
state_dir: ` + quoteYAML(stateDir) + `
agents:
  shell:
    auto: ["/bin/sh", "-c", "echo started; sleep 30"]
  tui:
    tui: ["/bin/sh", "-c", "pwd; echo \"${OPENCODE_CONFIG-unset}\""]
    env_unset: ["OPENCODE_CONFIG"]
  relative:
    tui: ["./tools/agent.sh"]
repos:
  demo:
    path: ` + quoteYAML(repoDir) + `
    remote: upstream
    base: main
    worktree_root: ` + quoteYAML(root) + `
    worktree_prefix: demo-wt-
    repository: defilan/demo
    agent: shell
    default_mode: none
`
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return bin, configPath, repoDir, root
}

func quoteYAML(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

func runBinary(t *testing.T, bin string, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestE2EAutoAndTUI(t *testing.T) {
	bin, configPath, repoDir, root := setupE2E(t)
	targetAuto := filepath.Join(root, "demo-wt-1")
	targetTUI := filepath.Join(root, "demo-wt-2")

	out, err := runBinary(t, bin, []string{"OPENCODE_CONFIG=secret"}, "open", "2", "--repo", "demo", "--branch", "fix/tui-2", "--tui", "--agent", "tui", "--config", configPath)
	if err != nil {
		t.Fatalf("tui open: %v: %s", err, out)
	}
	if !strings.Contains(out, targetTUI) || !strings.Contains(out, "unset") {
		t.Fatalf("tui output = %q", out)
	}
	targetRelative := filepath.Join(root, "demo-wt-3")
	out, err = runBinary(t, bin, nil, "open", "3", "--repo", "demo", "--branch", "fix/rel-3", "--tui", "--agent", "relative", "--config", configPath)
	if err != nil {
		t.Fatalf("relative tui open: %v: %s", err, out)
	}
	if !strings.Contains(out, targetRelative) {
		t.Fatalf("relative tui output = %q", out)
	}

	out, err = runBinary(t, bin, nil, "open", "1", "--repo", "demo", "--branch", "fix/auto-1", "--auto", "--agent", "shell", "--config", configPath)
	if err != nil {
		t.Fatalf("auto open: %v: %s", err, out)
	}
	if !strings.Contains(out, "background run started") {
		t.Fatalf("auto open output = %q", out)
	}
	statusOut := ""
	deadline := time.Now().Add(5 * time.Second)
	for {
		statusOut, _ = runBinary(t, bin, nil, "status", "1", "--repo", "demo", "--config", configPath)
		if strings.Contains(statusOut, "state=running") && strings.Contains(statusOut, "(running)") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not become running: %q", statusOut)
		}
		time.Sleep(50 * time.Millisecond)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(configPath, "..", "state", "logs", "demo", "1.log"))
		if strings.Contains(string(data), "started") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("log did not contain started: %q", string(data))
		}
		time.Sleep(50 * time.Millisecond)
	}
	out, err = runBinary(t, bin, nil, "stop", "1", "--repo", "demo", "--config", configPath)
	if err != nil {
		t.Fatalf("stop: %v: %s", err, out)
	}
	if !strings.Contains(out, "stopped the run") {
		t.Fatalf("stop output = %q", out)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		statusOut, _ = runBinary(t, bin, nil, "status", "1", "--repo", "demo", "--config", configPath)
		if strings.Contains(statusOut, "(not running)") && strings.Contains(statusOut, "state=stopped") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not stop: %q", statusOut)
		}
		time.Sleep(50 * time.Millisecond)
	}
	out, err = runBinary(t, bin, nil, "done", "1", "--repo", "demo", "--config", configPath)
	if err != nil {
		t.Fatalf("done: %v: %s", err, out)
	}
	if _, err := os.Stat(targetAuto); !os.IsNotExist(err) {
		t.Fatalf("auto worktree still exists: %v", err)
	}
	if _, err := os.Stat(targetTUI); err != nil {
		t.Fatalf("tui worktree missing: %v", err)
	}
	runGitCLI(t, repoDir, "show-ref", "--verify", "refs/heads/fix/auto-1")
}

func TestE2EConcurrentAuto(t *testing.T) {
	bin, configPath, _, _ := setupE2E(t)
	args := []string{"open", "4", "--repo", "demo", "--branch", "fix/auto-4", "--auto", "--agent", "shell", "--config", configPath}
	type result struct {
		out string
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			cmd := exec.Command(bin, args...)
			out, err := cmd.CombinedOutput()
			results <- result{out: string(out), err: err}
		}()
	}
	close(start)
	success := 0
	active := 0
	for i := 0; i < 2; i++ {
		r := <-results
		switch {
		case r.err == nil:
			success++
		case strings.Contains(r.out, "already active"):
			active++
		default:
			t.Fatalf("unexpected concurrent result: %v: %s", r.err, r.out)
		}
	}
	if success != 1 || active != 1 {
		t.Fatalf("success=%d active=%d", success, active)
	}
	out, err := runBinary(t, bin, nil, "stop", "4", "--repo", "demo", "--config", configPath)
	if err != nil || !strings.Contains(out, "stopped the run") {
		t.Fatalf("stop: %v: %s", err, out)
	}
	out, err = runBinary(t, bin, nil, "done", "4", "--repo", "demo", "--config", configPath)
	if err != nil {
		t.Fatalf("done: %v: %s", err, out)
	}
}
