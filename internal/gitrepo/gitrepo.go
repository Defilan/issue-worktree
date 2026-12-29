package gitrepo

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Repo struct {
	Dir string
}

type Worktree struct {
	Path       string
	Branch     string
	Locked     bool
	LockReason string
}

func New(dir string) *Repo {
	return &Repo{Dir: dir}
}

func (r *Repo) run(args ...string) (string, error) {
	full := append([]string{"-C", r.Dir}, args...)
	cmd := exec.Command("git", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return stdout.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return stdout.String(), fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}

func CanonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	cur := abs
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func (r *Repo) Worktrees() ([]Worktree, error) {
	out, err := r.run("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var worktrees []Worktree
	var current *Worktree
	flush := func() {
		if current != nil {
			worktrees = append(worktrees, *current)
			current = nil
		}
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			flush()
			current = &Worktree{Path: strings.TrimPrefix(line, "worktree ")}
		case current == nil:
			continue
		case strings.HasPrefix(line, "branch refs/heads/"):
			current.Branch = strings.TrimPrefix(line, "branch refs/heads/")
		case line == "locked":
			current.Locked = true
		case strings.HasPrefix(line, "locked "):
			current.Locked = true
			current.LockReason = strings.TrimPrefix(line, "locked ")
		}
	}
	flush()
	return worktrees, nil
}

func FindWorktree(worktrees []Worktree, dir string) (Worktree, bool) {
	want := CanonicalPath(dir)
	for _, wt := range worktrees {
		if CanonicalPath(wt.Path) == want {
			return wt, true
		}
	}
	return Worktree{}, false
}

func (r *Repo) CommonDir() (string, error) {
	out, err := r.run("rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Dir, p)
	}
	return CanonicalPath(p), nil
}

func (r *Repo) RemoteURL(remote string) (string, error) {
	out, err := r.run("remote", "get-url", remote)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Repo) Fetch(remote string) error {
	_, err := r.run("fetch", "-q", remote)
	return err
}

func (r *Repo) RefExists(ref string) bool {
	cmd := exec.Command("git", "-C", r.Dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return cmd.Run() == nil
}

func (r *Repo) BranchExists(branch string) (bool, error) {
	cmd := exec.Command("git", "-C", r.Dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git show-ref %s: %w", branch, err)
}

func CheckBranchName(branch string) error {
	if branch == "" {
		return errors.New("branch name is empty")
	}
	cmd := exec.Command("git", "check-ref-format", "--branch", branch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("invalid branch name %q: %s", branch, msg)
		}
		return fmt.Errorf("invalid branch name %q", branch)
	}
	return nil
}

func (r *Repo) AddWorktree(dir, branch, startRef string, createBranch bool) error {
	var args []string
	if createBranch {
		args = []string{"worktree", "add", "-b", branch, dir, startRef}
	} else {
		args = []string{"worktree", "add", dir, branch}
	}
	_, err := r.run(args...)
	return err
}

func (r *Repo) UnsetUpstream(branch string) error {
	ref := "refs/heads/" + branch
	out, err := r.run("for-each-ref", "--format=%(upstream)", ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) == "" {
		return nil
	}
	if _, err := r.run("branch", "--unset-upstream", branch); err != nil {
		return err
	}
	out, err = r.run("for-each-ref", "--format=%(upstream)", ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("branch %s still has upstream %s", branch, strings.TrimSpace(out))
	}
	return nil
}

// EnsureLocked locks the worktree idempotently; the reason names issue-worktree done.
func (r *Repo) EnsureLocked(dir, reason string) error {
	worktrees, err := r.Worktrees()
	if err != nil {
		return err
	}
	wt, ok := FindWorktree(worktrees, dir)
	if !ok {
		return fmt.Errorf("%s is not a registered worktree", dir)
	}
	if wt.Locked {
		if wt.LockReason == reason {
			return nil
		}
		return fmt.Errorf("worktree %s is locked by another owner: %q", wt.Path, wt.LockReason)
	}
	_, err = r.run("worktree", "lock", "--reason", reason, wt.Path)
	if err != nil && strings.Contains(err.Error(), "already locked") {
		worktrees, rerr := r.Worktrees()
		if rerr != nil {
			return rerr
		}
		if updated, ok := FindWorktree(worktrees, dir); ok && updated.Locked && updated.LockReason == reason {
			return nil
		}
	}
	return err
}

func (r *Repo) Unlock(dir string) error {
	_, err := r.run("worktree", "unlock", dir)
	return err
}

func (r *Repo) AppendExcludes(entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	common, err := r.CommonDir()
	if err != nil {
		return err
	}
	path := filepath.Join(common, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	existing := map[string]bool{}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			existing[line] = true
		}
	}
	var missing []string
	for _, entry := range entries {
		if entry == "" || existing[entry] {
			continue
		}
		existing[entry] = true
		missing = append(missing, entry)
	}
	if len(missing) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix := ""
	if len(data) > 0 && data[len(data)-1] != '\n' {
		prefix = "\n"
	}
	if _, err := f.WriteString(prefix + strings.Join(missing, "\n") + "\n"); err != nil {
		return err
	}
	return nil
}

func (r *Repo) ApplySharedTools(worktree, sharedBin string, excludes []string) error {
	if sharedBin != "" {
		if err := os.MkdirAll(sharedBin, 0o755); err != nil {
			return err
		}
		link := filepath.Join(worktree, "bin")
		if _, err := os.Lstat(link); os.IsNotExist(err) {
			if err := os.Symlink(sharedBin, link); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return r.AppendExcludes(excludes)
}

func (r *Repo) IsDirty(dir string) (string, error) {
	out, err := r.runAt(dir, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

func (r *Repo) runAt(dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return stdout.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return stdout.String(), fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}

func (r *Repo) RemoveWorktree(dir string) error {
	_, err := r.run("worktree", "remove", dir)
	return err
}

func (r *Repo) CurrentBranch(dir string) (string, error) {
	out, err := r.runAt(dir, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
