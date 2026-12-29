package gitrepo

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, stderr.String())
	}
	return stdout.String()
}

func setupRepo(t *testing.T) (*Repo, string, string) {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "initial")
	remote := filepath.Join(base, "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, remote, "init", "--bare")
	runGit(t, dir, "remote", "add", "upstream", remote)
	runGit(t, dir, "push", "-q", "upstream", "main")
	root := filepath.Join(base, "trees")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return New(dir), dir, root
}

func TestWorktreeFreshLockAndReuse(t *testing.T) {
	repo, _, root := setupRepo(t)
	target := filepath.Join(root, "repo-wt-1")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	if !repo.RefExists("upstream/main") {
		t.Fatal("upstream/main missing after fetch")
	}
	exists, err := repo.BranchExists("fix/demo-1")
	if err != nil || exists {
		t.Fatalf("branch exists = %v, %v", exists, err)
	}
	if err := repo.AddWorktree(target, "fix/demo-1", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.UnsetUpstream("fix/demo-1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureLocked(target, "reason"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureLocked(target, "reason"); err != nil {
		t.Fatal(err)
	}
	worktrees, err := repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := FindWorktree(worktrees, target)
	if !ok {
		t.Fatal("worktree not found")
	}
	if !wt.Locked || wt.LockReason != "reason" || wt.Branch != "fix/demo-1" {
		t.Fatalf("worktree = %#v", wt)
	}
	if _, err := repo.CurrentBranch(target); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", target, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err := cmd.Run(); err == nil {
		t.Fatal("new branch unexpectedly has an upstream")
	}
}

func TestWorktreeExistingBranch(t *testing.T) {
	repo, dir, root := setupRepo(t)
	runGit(t, dir, "branch", "fix/existing")
	target := filepath.Join(root, "repo-wt-2")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	exists, err := repo.BranchExists("fix/existing")
	if err != nil || !exists {
		t.Fatalf("branch exists = %v, %v", exists, err)
	}
	if err := repo.AddWorktree(target, "fix/existing", "", false); err != nil {
		t.Fatal(err)
	}
	ref := strings.TrimSpace(runGit(t, target, "rev-parse", "--abbrev-ref", "HEAD"))
	if ref != "fix/existing" {
		t.Fatalf("branch = %q", ref)
	}
}

func TestWorktreeStaleRemoveTargetOnly(t *testing.T) {
	repo, _, root := setupRepo(t)
	other := filepath.Join(root, "repo-wt-other")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(other, "fix/other", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "repo-wt-3")
	if err := repo.AddWorktree(target, "fix/stale-3", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureLocked(target, "reason"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	worktrees, err := repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := FindWorktree(worktrees, target); !ok {
		t.Fatal("missing worktree is not listed")
	}
	if err := repo.Unlock(target); err != nil {
		t.Fatal(err)
	}
	if err := repo.RemoveWorktree(target); err != nil {
		t.Fatal(err)
	}
	worktrees, err = repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := FindWorktree(worktrees, target); ok {
		t.Fatal("stale target is still listed after remove")
	}
	if _, ok := FindWorktree(worktrees, other); !ok {
		t.Fatal("unrelated stale registration was removed")
	}
}

func TestNewBranchWithoutAutoSetupMerge(t *testing.T) {
	repo, dir, root := setupRepo(t)
	runGit(t, dir, "config", "branch.autoSetupMerge", "false")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "repo-wt-noauto")
	if err := repo.AddWorktree(target, "fix/noauto", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.UnsetUpstream("fix/noauto"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureLocked(target, "issue-worktree: remove with issue-worktree done 1"); err != nil {
		t.Fatal(err)
	}
	out := strings.TrimSpace(runGit(t, target, "for-each-ref", "--format=%(upstream)", "refs/heads/fix/noauto"))
	if out != "" {
		t.Fatalf("upstream = %q", out)
	}
	worktrees, err := repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := FindWorktree(worktrees, target)
	if !ok || !wt.Locked {
		t.Fatalf("worktree = %#v ok=%v", wt, ok)
	}
}

func TestLockForeignOwnerRefused(t *testing.T) {
	repo, _, root := setupRepo(t)
	target := filepath.Join(root, "repo-wt-lock")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(target, "fix/lock", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.run("worktree", "lock", "--reason", "keep", target); err != nil {
		t.Fatal(err)
	}
	err := repo.EnsureLocked(target, "issue-worktree: remove with issue-worktree done 1")
	if err == nil || !strings.Contains(err.Error(), "another owner") {
		t.Fatalf("error = %v", err)
	}
}

func TestSharedBinAndExcludeIdempotent(t *testing.T) {
	repo, _, root := setupRepo(t)
	target := filepath.Join(root, "repo-wt-4")
	shared := filepath.Join(root, "shared-bin")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(target, "fix/shared-4", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := repo.ApplySharedTools(target, shared, []string{"/bin"}); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(target, "bin")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("bin is not a symlink: %v", info.Mode())
	}
	dest, err := os.Readlink(link)
	if err != nil || dest != shared {
		t.Fatalf("symlink dest = %q, %v", dest, err)
	}
	common, err := repo.CommonDir()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(common, "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if line == "/bin" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("exclude count = %d, content %q", count, string(data))
	}
}

func TestAppendExcludesNoTrailingNewline(t *testing.T) {
	repo, _, _ := setupRepo(t)
	common, err := repo.CommonDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(common, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("foo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendExcludes([]string{"bar", "foo", "bar"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "foo\nbar\n" {
		t.Fatalf("exclude content = %q", string(data))
	}
}

func TestDirtyAndRemove(t *testing.T) {
	repo, _, root := setupRepo(t)
	target := filepath.Join(root, "repo-wt-5")
	if err := repo.Fetch("upstream"); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddWorktree(target, "fix/dirty-5", "upstream/main", true); err != nil {
		t.Fatal(err)
	}
	dirty, err := repo.IsDirty(target)
	if err != nil || dirty != "" {
		t.Fatalf("clean dirty = %q, %v", dirty, err)
	}
	if err := os.WriteFile(filepath.Join(target, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err = repo.IsDirty(target)
	if err != nil || !strings.Contains(dirty, "new.txt") {
		t.Fatalf("dirty = %q, %v", dirty, err)
	}
	if err := repo.RemoveWorktree(target); err == nil {
		t.Fatal("remove succeeded on dirty worktree")
	}
	if err := os.Remove(filepath.Join(target, "new.txt")); err != nil {
		t.Fatal(err)
	}
	if err := repo.RemoveWorktree(target); err != nil {
		t.Fatal(err)
	}
	exists, err := repo.BranchExists("fix/dirty-5")
	if err != nil || !exists {
		t.Fatalf("branch exists = %v, %v", exists, err)
	}
}

func TestCanonicalPathResolvesSymlink(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got := CanonicalPath(filepath.Join(link, "child"))
	wantReal, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(wantReal, "child")
	if got != want {
		t.Fatalf("CanonicalPath = %q, want %q", got, want)
	}
}

func TestCheckBranchName(t *testing.T) {
	if err := CheckBranchName("fix/demo-1"); err != nil {
		t.Fatal(err)
	}
	if err := CheckBranchName("fix/-1"); err != nil {
		t.Fatal(err)
	}
	if err := CheckBranchName("bad name"); err == nil {
		t.Fatal("expected error")
	}
	if err := CheckBranchName(""); err == nil {
		t.Fatal("expected error for empty branch")
	}
}
