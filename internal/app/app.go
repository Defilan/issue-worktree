package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/defilan/issue-worktree/internal/config"
	"github.com/defilan/issue-worktree/internal/gitrepo"
	"github.com/defilan/issue-worktree/internal/issue"
	"github.com/defilan/issue-worktree/internal/launch"
	"github.com/defilan/issue-worktree/internal/platform"
	"github.com/defilan/issue-worktree/internal/run"
)

type Service struct {
	Config      *config.Config
	Out         io.Writer
	Err         io.Writer
	SelfPath    string
	Exec        func(dir string, argv []string, envUnset []string) error
	CopyPrompt  func(string) error
	StopTimeout time.Duration
}

type OpenOptions struct {
	Repo    string
	Issue   string
	Branch  string
	Agent   string
	Mode    string
	ModeSet bool
	DryRun  bool
}

func New(cfg *config.Config, out, err io.Writer) *Service {
	return &Service{
		Config:      cfg,
		Out:         out,
		Err:         err,
		Exec:        launch.ExecReplace,
		CopyPrompt:  platform.CopyPrompt,
		StopTimeout: 2 * time.Second,
	}
}

func ValidIssue(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// resolveMode reads the default only from repo config; never implicitly auto.
func resolveMode(repo config.Repo, opts OpenOptions) string {
	if opts.ModeSet {
		return opts.Mode
	}
	if repo.DefaultMode == "" {
		return "none"
	}
	return repo.DefaultMode
}

func lockReason(issueID string) string {
	return "issue-worktree: remove with issue-worktree done " + issueID
}

func (s *Service) Open(ctx context.Context, opts OpenOptions) error {
	if !ValidIssue(opts.Issue) {
		return fmt.Errorf("issue must be numeric, got %q", opts.Issue)
	}
	repo, err := s.repoConfig(opts.Repo)
	if err != nil {
		return err
	}
	if err := ensureDir(repo.Path, "repo path"); err != nil {
		return err
	}
	if err := ensureDir(repo.WorktreeRoot, "worktree_root"); err != nil {
		return err
	}
	mode := resolveMode(repo, opts)
	switch mode {
	case "none", "tui", "auto":
	default:
		return fmt.Errorf("invalid mode %q", mode)
	}

	agentName := opts.Agent
	if agentName == "" {
		agentName = repo.Agent
	}
	var agent config.Agent
	if agentName != "" {
		var ok bool
		agent, ok = s.Config.Agents[agentName]
		if !ok {
			return fmt.Errorf("unknown agent %q", agentName)
		}
	}
	var template []string
	if mode != "none" {
		if agentName == "" {
			return fmt.Errorf("mode %q requires an agent", mode)
		}
		if mode == "tui" {
			template = agent.TUI
		} else {
			template = agent.Auto
		}
		if len(template) == 0 {
			return fmt.Errorf("agent %q has no %s command", agentName, mode)
		}
	}

	target := gitrepo.CanonicalPath(filepath.Join(repo.WorktreeRoot, repo.WorktreePrefix+opts.Issue))
	wtRepo := gitrepo.New(repo.Path)
	statePath := run.StatePath(s.Config.StateDir, opts.Repo, opts.Issue)
	logPath := run.LogPath(s.Config.StateDir, opts.Repo, opts.Issue)
	lockPath := run.LockPath(s.Config.StateDir, opts.Repo, opts.Issue)
	reason := lockReason(opts.Issue)
	activeErr := func(err error) error {
		if errors.Is(err, run.ErrAlreadyActive) {
			return fmt.Errorf("a background run for #%s is already active: issue-worktree status %s --repo %s", opts.Issue, opts.Issue, opts.Repo)
		}
		return err
	}
	repository := repo.Repository
	repositoryLookedUp := repository != ""
	getRepository := func() (string, error) {
		if repositoryLookedUp {
			return repository, nil
		}
		repositoryLookedUp = true
		raw, err := wtRepo.RemoteURL(repo.Remote)
		if err != nil {
			return "", err
		}
		slug, ok := issue.ParseGitHubRemote(raw)
		if !ok {
			return "", fmt.Errorf("remote %q is not a GitHub URL; set repository or pass --branch", repo.Remote)
		}
		repository = slug
		return repository, nil
	}

	var lifecycleLock *platform.FileLock
	if !opts.DryRun {
		if mode == "auto" {
			if err := run.CheckInactive(statePath); err != nil {
				return activeErr(err)
			}
		}
		lifecycleLock, err = platform.AcquireLock(lockPath)
		if err != nil {
			return err
		}
		defer lifecycleLock.Release()
		if mode == "auto" {
			if err := run.CheckInactive(statePath); err != nil {
				return activeErr(err)
			}
		}
	}

	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		return err
	}
	wtInfo, registered := gitrepo.FindWorktree(worktrees, target)
	reuse := false
	stale := false
	if registered {
		if _, err := os.Stat(target); err != nil {
			if !os.IsNotExist(err) {
				return err
			}
			stale = true
		} else {
			reuse = true
		}
	} else if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("%s exists but is not a worktree of %s; move it first", target, repo.Path)
	} else if !os.IsNotExist(err) {
		return err
	}

	branch := opts.Branch
	if reuse {
		branch = wtInfo.Branch
		if branch == "" {
			branch, err = wtRepo.CurrentBranch(target)
			if err != nil {
				return err
			}
		}
		_, _ = getRepository()
	} else {
		if branch == "" {
			slug, err := getRepository()
			if err != nil {
				return err
			}
			meta, err := issue.View(ctx, slug, opts.Issue)
			if err != nil {
				return err
			}
			if meta.State != "OPEN" {
				fmt.Fprintf(s.Err, "warning: #%s is %s\n", opts.Issue, meta.State)
			}
			branch = issue.BranchName(meta, repo.FeatureLabels)
		}
		if err := gitrepo.CheckBranchName(branch); err != nil {
			return err
		}
		if opts.Branch != "" {
			_, _ = getRepository()
		}
	}

	vars := baseVars(opts.Repo, opts.Issue, repository, branch, target)
	var prompt string
	var argv []string
	if mode != "none" {
		if mode != "auto" || launch.UsesPlaceholder(template, "prompt") {
			prompt, err = addPrompt(vars, agent.Prompt)
			if err != nil {
				return err
			}
		}
		argv, err = launch.Expand(template, vars)
		if err != nil {
			return fmt.Errorf("%s command: %w", mode, err)
		}
	}

	if opts.DryRun {
		action := "would create"
		if reuse {
			action = "would reuse"
		} else if stale {
			action = "would recreate"
		}
		fmt.Fprintf(s.Out, "repo: %s (%s)\n", opts.Repo, repo.Path)
		fmt.Fprintf(s.Out, "branch: %s\n", branch)
		fmt.Fprintf(s.Out, "worktree: %s (%s)\n", target, action)
		fmt.Fprintf(s.Out, "mode: %s\n", mode)
		if agentName != "" {
			fmt.Fprintf(s.Out, "agent: %s\n", agentName)
		}
		if mode != "none" {
			fmt.Fprintf(s.Out, "command: %s\n", run.QuoteCommand(argv))
			fmt.Fprintf(s.Out, "env_unset: %v\n", agent.EnvUnset)
		}
		fmt.Fprintf(s.Out, "log: %s\n", logPath)
		fmt.Fprintf(s.Out, "state: %s\n", statePath)
		return nil
	}

	if reuse {
		fmt.Fprintf(s.Out, "reusing %s (%s)\n", target, branch)
	} else {
		if stale {
			if wtInfo.Locked {
				if wtInfo.LockReason != reason {
					return fmt.Errorf("worktree %s is locked by another owner: %q", target, wtInfo.LockReason)
				}
				if err := wtRepo.Unlock(target); err != nil {
					return err
				}
			}
			if err := wtRepo.RemoveWorktree(target); err != nil {
				return err
			}
			fmt.Fprintf(s.Out, "%s was deleted but is still registered; dropped the stale entry (the branch is kept)\n", target)
		}
		fmt.Fprintf(s.Out, "fetching %s...\n", repo.Remote)
		if err := wtRepo.Fetch(repo.Remote); err != nil {
			return err
		}
		exists, err := wtRepo.BranchExists(branch)
		if err != nil {
			return err
		}
		if exists {
			fmt.Fprintf(s.Out, "branch %s exists; checking it out in %s\n", branch, target)
			if err := wtRepo.AddWorktree(target, branch, "", false); err != nil {
				return err
			}
		} else {
			baseRef := repo.Remote + "/" + repo.Base
			if !wtRepo.RefExists(baseRef) {
				return fmt.Errorf("base ref %s not found in %s; check remote and base in config", baseRef, repo.Path)
			}
			fmt.Fprintf(s.Out, "creating branch %s from %s\n", branch, baseRef)
			if err := wtRepo.AddWorktree(target, branch, baseRef, true); err != nil {
				return err
			}
			if err := wtRepo.UnsetUpstream(branch); err != nil {
				return err
			}
		}
		if err := wtRepo.ApplySharedTools(target, repo.SharedBin, repo.Exclude); err != nil {
			return err
		}
	}
	if err := wtRepo.EnsureLocked(target, reason); err != nil {
		return err
	}
	fmt.Fprintln(s.Out)
	fmt.Fprintf(s.Out, "worktree: %s\n", target)
	fmt.Fprintf(s.Out, "branch:   %s\n", branch)

	switch mode {
	case "none":
		return nil
	case "tui":
		if prompt != "" {
			if agent.PromptClipboard {
				if err := s.copyPrompt(prompt); err != nil {
					fmt.Fprintf(s.Err, "issue-worktree: warning: could not copy prompt to clipboard: %v\n", err)
				} else {
					fmt.Fprintln(s.Out, "prompt copied to clipboard")
				}
			}
			fmt.Fprintf(s.Out, "prompt: %s\n", prompt)
		}
		return s.exec(target, argv, agent.EnvUnset)
	case "auto":
		st, err := run.Start(run.StartOptions{
			SelfPath:   s.SelfPath,
			StatePath:  statePath,
			LogPath:    logPath,
			LockPath:   lockPath,
			Lock:       lifecycleLock,
			Profile:    opts.Repo,
			Issue:      opts.Issue,
			Agent:      agentName,
			Repository: repository,
			Branch:     branch,
			Worktree:   target,
			Command:    argv,
			EnvUnset:   agent.EnvUnset,
		})
		if err != nil {
			return activeErr(err)
		}
		fmt.Fprintf(s.Out, "\nbackground run started for #%s (pid %d, profile %s).\n", opts.Issue, st.PID, opts.Repo)
		fmt.Fprintf(s.Out, "  follow:   issue-worktree watch %s --repo %s\n", opts.Issue, opts.Repo)
		fmt.Fprintf(s.Out, "  status:   issue-worktree status %s --repo %s\n", opts.Issue, opts.Repo)
		fmt.Fprintf(s.Out, "  stop:     issue-worktree stop %s --repo %s\n", opts.Issue, opts.Repo)
		fmt.Fprintf(s.Out, "  log:      %s\n", logPath)
		fmt.Fprintf(s.Out, "  state:    %s\n", statePath)
		return nil
	default:
		return fmt.Errorf("invalid mode %q", mode)
	}
}

func (s *Service) Status(profile, issueID string) error {
	if _, err := s.repoConfig(profile); err != nil {
		return err
	}
	if !ValidIssue(issueID) {
		return fmt.Errorf("issue must be numeric, got %q", issueID)
	}
	statePath := run.StatePath(s.Config.StateDir, profile, issueID)
	err := run.Status(statePath, s.Out)
	if errors.Is(err, run.ErrNoState) {
		fmt.Fprintf(s.Out, "no background run recorded for #%s in %s\n", issueID, profile)
		return nil
	}
	return err
}

func (s *Service) Watch(ctx context.Context, profile, issueID string) error {
	if _, err := s.repoConfig(profile); err != nil {
		return err
	}
	if !ValidIssue(issueID) {
		return fmt.Errorf("issue must be numeric, got %q", issueID)
	}
	statePath := run.StatePath(s.Config.StateDir, profile, issueID)
	st, err := run.ReadState(statePath)
	if errors.Is(err, run.ErrNoState) {
		return fmt.Errorf("no background run recorded for #%s in %s", issueID, profile)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "following #%s (%s); ctrl-c to stop watching, the run keeps going\n", issueID, st.State)
	return run.Watch(ctx, statePath, st.Log, s.Out)
}

func (s *Service) Stop(profile, issueID string) error {
	if _, err := s.repoConfig(profile); err != nil {
		return err
	}
	if !ValidIssue(issueID) {
		return fmt.Errorf("issue must be numeric, got %q", issueID)
	}
	lifecycleLock, err := platform.AcquireLock(run.LockPath(s.Config.StateDir, profile, issueID))
	if err != nil {
		return err
	}
	defer lifecycleLock.Release()
	statePath := run.StatePath(s.Config.StateDir, profile, issueID)
	result, err := run.Stop(statePath, s.StopTimeout)
	if errors.Is(err, run.ErrNoState) {
		fmt.Fprintf(s.Out, "no background run is active for #%s in %s\n", issueID, profile)
		return nil
	}
	if err != nil {
		return err
	}
	switch result {
	case run.StopNotRunning:
		fmt.Fprintf(s.Out, "no background run is active for #%s in %s\n", issueID, profile)
	case run.StopStopped:
		worktree := ""
		if st, err := run.ReadState(statePath); err == nil {
			worktree = st.Worktree
		}
		fmt.Fprintf(s.Out, "stopped the run for #%s; the worktree %s is left as it is\n", issueID, worktree)
	case run.StopStillRunning:
		fmt.Fprintf(s.Out, "sent SIGTERM to the run for #%s; it is still running\n", issueID)
	}
	return nil
}

func (s *Service) Resume(profile, issueID string) error {
	repo, err := s.repoConfig(profile)
	if err != nil {
		return err
	}
	if !ValidIssue(issueID) {
		return fmt.Errorf("issue must be numeric, got %q", issueID)
	}
	lifecycleLock, err := platform.AcquireLock(run.LockPath(s.Config.StateDir, profile, issueID))
	if err != nil {
		return err
	}
	defer lifecycleLock.Release()
	statePath := run.StatePath(s.Config.StateDir, profile, issueID)
	st, err := run.ReadState(statePath)
	if errors.Is(err, run.ErrNoState) {
		return fmt.Errorf("no background run recorded for #%s in %s", issueID, profile)
	}
	if err != nil {
		return err
	}
	if run.IsAlive(st) {
		return fmt.Errorf("the run for #%s is still going; use watch, or stop it first", issueID)
	}
	agent, ok := s.Config.Agents[st.Agent]
	if !ok {
		return fmt.Errorf("unknown agent %q", st.Agent)
	}
	if len(agent.Resume) == 0 {
		return fmt.Errorf("agent %q has no resume command", st.Agent)
	}
	if err := ensureDir(repo.Path, "repo path"); err != nil {
		return err
	}
	wtRepo := gitrepo.New(repo.Path)
	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		return err
	}
	if _, ok := gitrepo.FindWorktree(worktrees, st.Worktree); !ok {
		return fmt.Errorf("worktree %s is not registered for %s", st.Worktree, repo.Path)
	}
	if err := ensureDir(st.Worktree, "worktree"); err != nil {
		return err
	}
	vars := baseVars(profile, issueID, st.Repository, st.Branch, st.Worktree)
	if launch.UsesPlaceholder(agent.Resume, "prompt") {
		if _, err := addPrompt(vars, agent.Prompt); err != nil {
			return err
		}
	}
	argv, err := launch.Expand(agent.Resume, vars)
	if err != nil {
		if agent.SessionRegexp() == nil {
			return fmt.Errorf("%w (agent %q has no session_pattern)", err, st.Agent)
		}
		session, serr := run.ExtractSession(st.Log, agent.SessionRegexp())
		if serr != nil {
			return fmt.Errorf("%w: %v", err, serr)
		}
		vars["session"] = session
		argv, err = launch.Expand(agent.Resume, vars)
		if err != nil {
			return err
		}
	}
	return s.exec(st.Worktree, argv, agent.EnvUnset)
}

// Done removes only a registered worktree; it never forces removal or deletes the branch.
func (s *Service) Done(profile, issueID string) error {
	repo, err := s.repoConfig(profile)
	if err != nil {
		return err
	}
	if !ValidIssue(issueID) {
		return fmt.Errorf("issue must be numeric, got %q", issueID)
	}
	if err := ensureDir(repo.Path, "repo path"); err != nil {
		return err
	}
	lifecycleLock, err := platform.AcquireLock(run.LockPath(s.Config.StateDir, profile, issueID))
	if err != nil {
		return err
	}
	defer lifecycleLock.Release()
	target := gitrepo.CanonicalPath(filepath.Join(repo.WorktreeRoot, repo.WorktreePrefix+issueID))
	statePath := run.StatePath(s.Config.StateDir, profile, issueID)
	if st, err := run.ReadState(statePath); err == nil {
		if run.IsAlive(st) {
			return fmt.Errorf("a background run for #%s is active; stop it first", issueID)
		}
	} else if !errors.Is(err, run.ErrNoState) {
		return err
	}
	wtRepo := gitrepo.New(repo.Path)
	worktrees, err := wtRepo.Worktrees()
	if err != nil {
		return err
	}
	wtInfo, ok := gitrepo.FindWorktree(worktrees, target)
	if !ok {
		return fmt.Errorf("%s is not a worktree of %s", target, repo.Path)
	}
	reason := lockReason(issueID)
	if wtInfo.Locked && wtInfo.LockReason != reason {
		return fmt.Errorf("worktree %s is locked by another owner: %q", target, wtInfo.LockReason)
	}
	if _, err := os.Stat(target); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("worktree directory %s is missing; run open to repair the registration", target)
		}
		return err
	}
	dirty, err := wtRepo.IsDirty(target)
	if err != nil {
		return err
	}
	if dirty != "" {
		return fmt.Errorf("%s has uncommitted changes:\n%s", target, dirty)
	}
	pids, err := platform.ProcessesInDir(target)
	if err != nil {
		return fmt.Errorf("inspect processes in %s: %w", target, err)
	}
	if len(pids) > 0 {
		return fmt.Errorf("processes are running in %s (pids %v); stop them first", target, pids)
	}
	branch := wtInfo.Branch
	if branch == "" {
		branch, _ = wtRepo.CurrentBranch(target)
	}
	if wtInfo.Locked {
		if err := wtRepo.Unlock(target); err != nil {
			return err
		}
	}
	if err := wtRepo.RemoveWorktree(target); err != nil {
		if wtInfo.Locked {
			_ = wtRepo.EnsureLocked(target, reason)
		}
		return err
	}
	if err := os.Remove(statePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removed worktree but could not remove state file: %w", err)
	}
	logPath := run.LogPath(s.Config.StateDir, profile, issueID)
	fmt.Fprintf(s.Out, "removed %s\n", target)
	if branch != "" {
		fmt.Fprintf(s.Out, "kept branch %s\n", branch)
	}
	if _, err := os.Stat(logPath); err == nil {
		fmt.Fprintf(s.Out, "kept log %s\n", logPath)
	}
	return nil
}

func (s *Service) repoConfig(name string) (config.Repo, error) {
	repo, ok := s.Config.Repos[name]
	if !ok {
		return config.Repo{}, fmt.Errorf("unknown repo profile %q", name)
	}
	return repo, nil
}

func ensureDir(path, label string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s %s: %w", label, path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %s is not a directory", label, path)
	}
	return nil
}

func baseVars(profile, issueID, repository, branch, worktree string) map[string]string {
	vars := map[string]string{
		"issue":    issueID,
		"profile":  profile,
		"branch":   branch,
		"worktree": worktree,
	}
	if repository != "" {
		vars["repository"] = repository
	}
	return vars
}

func addPrompt(vars map[string]string, template string) (string, error) {
	if template == "" {
		return "", nil
	}
	prompt, err := launch.ExpandText(template, vars)
	if err != nil {
		return "", err
	}
	if prompt != "" {
		vars["prompt"] = prompt
	}
	return prompt, nil
}

func (s *Service) exec(dir string, argv []string, envUnset []string) error {
	if s.Exec != nil {
		return s.Exec(dir, argv, envUnset)
	}
	return launch.ExecReplace(dir, argv, envUnset)
}

func (s *Service) copyPrompt(prompt string) error {
	if s.CopyPrompt != nil {
		return s.CopyPrompt(prompt)
	}
	return platform.CopyPrompt(prompt)
}
