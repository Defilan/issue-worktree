package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/defilan/issue-worktree/internal/config"
	"github.com/defilan/issue-worktree/internal/gitrepo"
	"github.com/defilan/issue-worktree/internal/platform"
	"github.com/defilan/issue-worktree/internal/run"
)

type testEnv struct {
	svc       *Service
	out       *bytes.Buffer
	errOut    *bytes.Buffer
	repoDir   string
	root      string
	stateDir  string
	remote    string
	mu        sync.Mutex
	execCalls []execCall
	prompts   []string
}

type execCall struct {
	dir      string
	argv     []string
	envUnset []string
}

func runGitApp(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return stdout.String()
}

func setupTest(t *testing.T, defaultMode string) *testEnv {
	t.Helper()
	base := t.TempDir()
	repoDir := filepath.Join(base, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, repoDir, "init", "-b", "main")
	runGitApp(t, repoDir, "config", "user.name", "Test")
	runGitApp(t, repoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, repoDir, "add", "README.md")
	runGitApp(t, repoDir, "commit", "-m", "initial")
	remote := filepath.Join(base, "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, remote, "init", "--bare")
	runGitApp(t, repoDir, "remote", "add", "upstream", remote)
	runGitApp(t, repoDir, "push", "-q", "upstream", "main")
	root := filepath.Join(base, "trees")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(base, "state")
	cfgPath := filepath.Join(base, "config.yaml")
	content := fmt.Sprintf(`
state_dir: %q
agents:
  fake:
    tui: ["fake-agent", "{branch}"]
    auto: ["fake-auto", "{issue}", "{prompt}"]
    resume: ["fake-resume", "{session}", "{worktree}"]
    prompt: "Plan {repository}#{issue}."
    prompt_clipboard: true
    env_unset: ["OPENCODE_CONFIG"]
    session_pattern: '"sessionID":"(ses_[^"]+)"'
repos:
  demo:
    path: %q
    remote: upstream
    base: main
    worktree_root: %q
    worktree_prefix: demo-wt-
    repository: defilan/demo
    agent: fake
    default_mode: %s
`, stateDir, repoDir, root, defaultMode)
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{
		out:      &bytes.Buffer{},
		errOut:   &bytes.Buffer{},
		repoDir:  repoDir,
		root:     root,
		stateDir: stateDir,
		remote:   remote,
	}
	svc := New(cfg, env.out, env.errOut)
	svc.Exec = func(dir string, argv []string, envUnset []string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.execCalls = append(env.execCalls, execCall{dir: dir, argv: append([]string(nil), argv...), envUnset: append([]string(nil), envUnset...)})
		return nil
	}
	svc.CopyPrompt = func(prompt string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.prompts = append(env.prompts, prompt)
		return nil
	}
	env.svc = svc
	return env
}

func (e *testEnv) execCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.execCalls)
}

func (e *testEnv) target(issueID string) string {
	return gitrepo.CanonicalPath(filepath.Join(e.root, "demo-wt-"+issueID))
}

func TestOpenNoLaunchCreatesAndReuses(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "1", Branch: "fix/demo-1", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("1")
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	wtRepo := gitrepo.New(env.repoDir)
	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := gitrepo.FindWorktree(worktrees, target)
	if !ok || !wt.Locked || wt.Branch != "fix/demo-1" {
		t.Fatalf("worktree = %#v, ok=%v", wt, ok)
	}
	if len(env.execCalls) != 0 {
		t.Fatalf("exec called: %#v", env.execCalls)
	}
	env.out.Reset()
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.out.String(), "reusing") {
		t.Fatalf("out = %q", env.out.String())
	}
}

func TestOpenDefaultModeNone(t *testing.T) {
	env := setupTest(t, "none")
	if err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "2", Branch: "fix/demo-2"}); err != nil {
		t.Fatal(err)
	}
	if len(env.execCalls) != 0 {
		t.Fatalf("exec called: %#v", env.execCalls)
	}
	if _, err := os.Stat(run.StatePath(env.stateDir, "demo", "2")); !os.IsNotExist(err) {
		t.Fatalf("state exists: %v", err)
	}
}

func TestOpenDryRunCreatesNothing(t *testing.T) {
	env := setupTest(t, "none")
	_ = exec.Command("git", "-C", env.repoDir, "update-ref", "-d", "refs/remotes/upstream/main").Run()
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "3", Branch: "fix/demo-3", Mode: "tui", ModeSet: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(env.target("3")); !os.IsNotExist(err) {
		t.Fatalf("worktree exists: %v", err)
	}
	if _, err := os.Stat(run.StatePath(env.stateDir, "demo", "3")); !os.IsNotExist(err) {
		t.Fatalf("state exists: %v", err)
	}
	if _, err := os.Stat(run.LogPath(env.stateDir, "demo", "3")); !os.IsNotExist(err) {
		t.Fatalf("log exists: %v", err)
	}
	if len(env.execCalls) != 0 || len(env.prompts) != 0 {
		t.Fatalf("side effects: exec=%#v prompts=%#v", env.execCalls, env.prompts)
	}
	if err := exec.Command("git", "-C", env.repoDir, "show-ref", "--verify", "--quiet", "refs/remotes/upstream/main").Run(); err == nil {
		t.Fatal("dry run fetched upstream/main")
	}
	out := env.out.String()
	if !strings.Contains(out, "would create") || !strings.Contains(out, "command:") {
		t.Fatalf("out = %q", out)
	}
}

func TestOpenTUIExecAndPrompt(t *testing.T) {
	env := setupTest(t, "none")
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "4", Branch: "fix/demo-4", Mode: "tui", ModeSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.execCalls) != 1 {
		t.Fatalf("exec calls = %#v", env.execCalls)
	}
	call := env.execCalls[0]
	if call.dir != env.target("4") {
		t.Fatalf("dir = %q", call.dir)
	}
	wantArgv := []string{"fake-agent", "fix/demo-4"}
	if len(call.argv) != len(wantArgv) || call.argv[0] != wantArgv[0] || call.argv[1] != wantArgv[1] {
		t.Fatalf("argv = %#v", call.argv)
	}
	if len(call.envUnset) != 1 || call.envUnset[0] != "OPENCODE_CONFIG" {
		t.Fatalf("envUnset = %#v", call.envUnset)
	}
	if len(env.prompts) != 1 || env.prompts[0] != "Plan defilan/demo#4." {
		t.Fatalf("prompts = %#v", env.prompts)
	}
}

func TestOpenUnregisteredDirRefused(t *testing.T) {
	env := setupTest(t, "none")
	target := env.target("5")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "5", Branch: "fix/demo-5", Mode: "none", ModeSet: true})
	if err == nil || !strings.Contains(err.Error(), "not a worktree") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("existing dir was modified: %v", err)
	}
}

func TestOpenStaleRegistrationRecreated(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "6", Branch: "fix/demo-6", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("6")
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	env.out.Reset()
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.out.String(), "deleted but is still registered") {
		t.Fatalf("out = %q", env.out.String())
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	wtRepo := gitrepo.New(env.repoDir)
	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := gitrepo.FindWorktree(worktrees, target)
	if !ok || !wt.Locked {
		t.Fatalf("worktree = %#v, ok=%v", wt, ok)
	}
}

func TestOpenAutoAlreadyActive(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "7", Branch: "fix/demo-7", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	statePath := run.StatePath(env.stateDir, "demo", "7")
	st := &run.State{
		Profile: "demo", Issue: "7", Agent: "fake", Branch: "fix/demo-7", Worktree: env.target("7"),
		PID: os.Getpid(), PGID: os.Getpid(), Log: run.LogPath(env.stateDir, "demo", "7"), State: run.StateRunning, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "7", Branch: "fix/demo-7", Mode: "auto", ModeSet: true})
	if err == nil || !strings.Contains(err.Error(), "already active") {
		t.Fatalf("error = %v", err)
	}
}

func TestResumeRequiresSession(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "8", Branch: "fix/demo-8", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	worktree := env.target("8")
	statePath := run.StatePath(env.stateDir, "demo", "8")
	logPath := run.LogPath(env.stateDir, "demo", "8")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("no session yet\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		Profile: "demo", Issue: "8", Agent: "fake", Repository: "defilan/demo", Branch: "fix/demo-8", Worktree: worktree,
		PID: 0, PGID: 0, Log: logPath, State: run.StateExited, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	err := env.svc.Resume("demo", "8")
	if err == nil || (!strings.Contains(err.Error(), "session") && !strings.Contains(err.Error(), "not found")) {
		t.Fatalf("error = %v", err)
	}
	if len(env.execCalls) != 0 {
		t.Fatalf("exec called: %#v", env.execCalls)
	}
	if err := os.WriteFile(logPath, []byte("{\"sessionID\":\"ses_abc\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Resume("demo", "8"); err != nil {
		t.Fatal(err)
	}
	if len(env.execCalls) != 1 {
		t.Fatalf("exec calls = %#v", env.execCalls)
	}
	call := env.execCalls[0]
	if call.dir != worktree || len(call.argv) != 3 || call.argv[0] != "fake-resume" || call.argv[1] != "ses_abc" || call.argv[2] != worktree {
		t.Fatalf("call = %#v", call)
	}
}

func TestResumeRefusesUnregisteredWorktree(t *testing.T) {
	env := setupTest(t, "none")
	worktree := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := run.StatePath(env.stateDir, "demo", "13")
	logPath := run.LogPath(env.stateDir, "demo", "13")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("{\"sessionID\":\"ses_abc\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		Profile: "demo", Issue: "13", Agent: "fake", Repository: "defilan/demo", Branch: "fix/demo-13", Worktree: worktree,
		PID: 0, PGID: 0, Log: logPath, State: run.StateExited, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	err := env.svc.Resume("demo", "13")
	if err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("error = %v", err)
	}
	if len(env.execCalls) != 0 {
		t.Fatalf("exec called: %#v", env.execCalls)
	}
}

func TestStopSerializesWithLifecycleLock(t *testing.T) {
	env := setupTest(t, "none")
	lock, err := platform.AcquireLock(run.LockPath(env.stateDir, "demo", "30"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- env.svc.Stop("demo", "30")
	}()
	select {
	case err := <-done:
		t.Fatalf("Stop returned while lifecycle lock was held: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not continue after lock release")
	}
}

func TestResumeSerializesWithLifecycleLock(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "31", Branch: "fix/demo-31", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	statePath := run.StatePath(env.stateDir, "demo", "31")
	logPath := run.LogPath(env.stateDir, "demo", "31")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("{\"sessionID\":\"ses_abc\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		Profile: "demo", Issue: "31", Agent: "fake", Repository: "defilan/demo", Branch: "fix/demo-31", Worktree: env.target("31"),
		PID: 0, PGID: 0, Log: logPath, State: run.StateExited, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	lock, err := platform.AcquireLock(run.LockPath(env.stateDir, "demo", "31"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- env.svc.Resume("demo", "31")
	}()
	select {
	case err := <-done:
		t.Fatalf("Resume returned while lifecycle lock was held: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if count := env.execCount(); count != 0 {
		t.Fatalf("Resume executed before lock release: %d calls", count)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Resume did not continue after lock release")
	}
	if env.execCount() != 1 {
		t.Fatalf("Resume exec calls = %#v", env.execCalls)
	}
}

func TestResumeRefusesRunning(t *testing.T) {
	env := setupTest(t, "none")
	statePath := run.StatePath(env.stateDir, "demo", "9")
	st := &run.State{
		Profile: "demo", Issue: "9", Agent: "fake", Branch: "fix/demo-9", Worktree: t.TempDir(),
		PID: os.Getpid(), PGID: os.Getpid(), Log: filepath.Join(t.TempDir(), "9.log"), State: run.StateRunning, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Resume("demo", "9"); err == nil || !strings.Contains(err.Error(), "still going") {
		t.Fatalf("error = %v", err)
	}
}

func TestDoneRefusesDirtyAndRemovesClean(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "10", Branch: "fix/demo-10", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("10")
	dirtyFile := filepath.Join(target, "dirty.txt")
	if err := os.WriteFile(dirtyFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Done("demo", "10"); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("worktree removed while dirty: %v", err)
	}
	if err := os.Remove(dirtyFile); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Done("demo", "10"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
	wtRepo := gitrepo.New(env.repoDir)
	exists, err := wtRepo.BranchExists("fix/demo-10")
	if err != nil || !exists {
		t.Fatalf("branch exists = %v, %v", exists, err)
	}
	if !strings.Contains(env.out.String(), "kept branch fix/demo-10") {
		t.Fatalf("out = %q", env.out.String())
	}
}

func TestDoneRefusesProcessInWorktree(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "11", Branch: "fix/demo-11", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("11")
	cmd := exec.Command("/bin/sh", "-c", "sleep 30")
	cmd.Dir = target
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := env.svc.Done("demo", "11"); err != nil && strings.Contains(err.Error(), "processes are running") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Done did not observe the child process")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	if err := env.svc.Done("demo", "11"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
}

func TestOpenAutoActiveDoesNotMutate(t *testing.T) {
	env := setupTest(t, "none")
	statePath := run.StatePath(env.stateDir, "demo", "20")
	st := &run.State{
		Profile: "demo", Issue: "20", Agent: "fake", Branch: "fix/demo-20", Worktree: env.target("20"),
		PID: os.Getpid(), PGID: os.Getpid(), Log: run.LogPath(env.stateDir, "demo", "20"), State: run.StateRunning, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "20", Branch: "fix/demo-20", Mode: "auto", ModeSet: true})
	if err == nil || !strings.Contains(err.Error(), "already active") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(env.target("20")); !os.IsNotExist(err) {
		t.Fatalf("worktree created despite active run: %v", err)
	}
	if _, err := os.Stat(run.LockPath(env.stateDir, "demo", "20")); !os.IsNotExist(err) {
		t.Fatalf("lifecycle lock created despite active run: %v", err)
	}
}

func TestOpenExistingBranchWithoutBaseRef(t *testing.T) {
	env := setupTest(t, "none")
	runGitApp(t, env.repoDir, "branch", "fix/existing")
	empty := filepath.Join(t.TempDir(), "empty.git")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, empty, "init", "--bare")
	runGitApp(t, env.repoDir, "remote", "set-url", "upstream", empty)
	runGitApp(t, env.repoDir, "push", "-q", "upstream", "HEAD:refs/heads/other")
	_ = exec.Command("git", "-C", env.repoDir, "update-ref", "-d", "refs/remotes/upstream/main").Run()
	err := env.svc.Open(context.Background(), OpenOptions{Repo: "demo", Issue: "21", Branch: "fix/existing", Mode: "none", ModeSet: true})
	if err != nil {
		t.Fatal(err)
	}
	wtRepo := gitrepo.New(env.repoDir)
	branch, err := wtRepo.CurrentBranch(env.target("21"))
	if err != nil || branch != "fix/existing" {
		t.Fatalf("branch = %q, %v", branch, err)
	}
}

func TestOpenAutoUnusedPromptDoesNotRequireRepository(t *testing.T) {
	env := setupTest(t, "none")
	repo := env.svc.Config.Repos["demo"]
	repo.Repository = ""
	env.svc.Config.Repos["demo"] = repo
	agent := env.svc.Config.Agents["fake"]
	agent.Auto = []string{"fake-auto", "{issue}"}
	env.svc.Config.Agents["fake"] = agent
	err := env.svc.Open(context.Background(), OpenOptions{
		Repo: "demo", Issue: "22", Branch: "fix/demo-22", Mode: "auto", ModeSet: true, DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.out.String(), "command: \"fake-auto\" \"22\"") {
		t.Fatalf("out = %q", env.out.String())
	}
}

func TestDoneAndOpenRefuseForeignLock(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "23", Branch: "fix/demo-23", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("23")
	wtRepo := gitrepo.New(env.repoDir)
	if err := wtRepo.Unlock(target); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, env.repoDir, "worktree", "lock", "--reason", "keep", target)
	if err := env.svc.Open(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "another owner") {
		t.Fatalf("reuse error = %v", err)
	}
	if err := env.svc.Done("demo", "23"); err == nil || !strings.Contains(err.Error(), "another owner") {
		t.Fatalf("done error = %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("foreign-locked worktree was modified: %v", err)
	}
	if err := wtRepo.Unlock(target); err != nil {
		t.Fatal(err)
	}
	if err := wtRepo.EnsureLocked(target, lockReason("23")); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Done("demo", "23"); err != nil {
		t.Fatal(err)
	}
}

func TestOpenStaleForeignLockRefused(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "24", Branch: "fix/demo-24", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	target := env.target("24")
	wtRepo := gitrepo.New(env.repoDir)
	if err := wtRepo.Unlock(target); err != nil {
		t.Fatal(err)
	}
	runGitApp(t, env.repoDir, "worktree", "lock", "--reason", "keep", target)
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Open(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "another owner") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("stale worktree was recreated: %v", err)
	}
	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := gitrepo.FindWorktree(worktrees, target)
	if !ok || !wt.Locked || wt.LockReason != "keep" {
		t.Fatalf("registration changed: %#v ok=%v", wt, ok)
	}
}

func TestDoneRefusesRunningState(t *testing.T) {
	env := setupTest(t, "none")
	opts := OpenOptions{Repo: "demo", Issue: "12", Branch: "fix/demo-12", Mode: "none", ModeSet: true}
	if err := env.svc.Open(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	statePath := run.StatePath(env.stateDir, "demo", "12")
	st := &run.State{
		Profile: "demo", Issue: "12", Agent: "fake", Branch: "fix/demo-12", Worktree: env.target("12"),
		PID: os.Getpid(), PGID: os.Getpid(), Log: filepath.Join(t.TempDir(), "12.log"), State: run.StateRunning, StartedAt: time.Now().UTC(),
	}
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Done("demo", "12"); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(env.target("12")); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
	st.PID = 0
	st.PGID = 0
	if err := run.WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Done("demo", "12"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state file still exists: %v", err)
	}
}
