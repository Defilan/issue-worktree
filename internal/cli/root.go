package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/defilan/issue-worktree/internal/app"
	"github.com/defilan/issue-worktree/internal/config"
	"github.com/defilan/issue-worktree/internal/run"
	"github.com/spf13/cobra"
)

var version = "dev"

var executable = os.Executable

type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error {
	return e.Err
}

func usageErrorf(format string, args ...any) error {
	return &ExitError{Code: 2, Err: fmt.Errorf(format, args...)}
}

func Run(args []string, stdout, stderr io.Writer) int {
	root := NewRoot(stdout, stderr)
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		fmt.Fprintf(stderr, "issue-worktree: %v\n", exitErr.Err)
		return exitErr.Code
	}
	msg := err.Error()
	fmt.Fprintf(stderr, "issue-worktree: %v\n", err)
	if strings.HasPrefix(msg, "unknown command") ||
		strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "unknown shorthand flag") ||
		strings.Contains(msg, "flag needs an argument") {
		return 2
	}
	return 1
}

func NewRoot(out, errOut io.Writer) *cobra.Command {
	var configPath string
	root := &cobra.Command{
		Use:           "issue-worktree",
		Short:         "Create locked per-issue git worktrees and launch configured agents",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	root.SetOut(out)
	root.SetErr(errOut)
	root.PersistentFlags().StringVar(&configPath, "config", "", "path to config.yaml")

	service := func() (*app.Service, error) {
		cfg, err := config.Load(configPath)
		if err != nil {
			return nil, &ExitError{Code: 2, Err: err}
		}
		svc := app.New(cfg, out, errOut)
		if self, err := executable(); err == nil {
			svc.SelfPath = self
		}
		return svc, nil
	}

	issueArgs := func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return usageErrorf("accepts 1 issue argument, received %d", len(args))
		}
		if !app.ValidIssue(args[0]) {
			return usageErrorf("issue must be numeric, got %q", args[0])
		}
		return nil
	}
	requireRepo := func(repo string) error {
		if strings.TrimSpace(repo) == "" {
			return usageErrorf("--repo is required")
		}
		return nil
	}

	openCmd := &cobra.Command{
		Use:   "open <issue>",
		Short: "Create or reuse a worktree and optionally launch an agent",
		Args:  issueArgs,
	}
	var openRepo, openBranch, openAgent string
	var openTUI, openAuto, openNoLaunch, openDryRun bool
	openCmd.Flags().StringVar(&openRepo, "repo", "", "configured repo profile")
	openCmd.Flags().StringVar(&openBranch, "branch", "", "branch name override")
	openCmd.Flags().StringVar(&openAgent, "agent", "", "configured agent profile override")
	openCmd.Flags().BoolVar(&openTUI, "tui", false, "launch the interactive agent")
	openCmd.Flags().BoolVar(&openAuto, "auto", false, "launch the background auto command")
	openCmd.Flags().BoolVar(&openNoLaunch, "no-launch", false, "create or reuse the worktree only")
	openCmd.Flags().BoolVar(&openDryRun, "dry-run", false, "show the resolved action without side effects")
	openCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(openRepo); err != nil {
			return err
		}
		modes := 0
		mode := ""
		if openTUI {
			modes++
			mode = "tui"
		}
		if openAuto {
			modes++
			mode = "auto"
		}
		if openNoLaunch {
			modes++
			mode = "none"
		}
		if modes > 1 {
			return usageErrorf("--tui, --auto, and --no-launch are mutually exclusive")
		}
		svc, err := service()
		if err != nil {
			return err
		}
		return svc.Open(cmd.Context(), app.OpenOptions{
			Repo:    openRepo,
			Issue:   args[0],
			Branch:  openBranch,
			Agent:   openAgent,
			Mode:    mode,
			ModeSet: modes == 1,
			DryRun:  openDryRun,
		})
	}

	statusCmd := &cobra.Command{
		Use:   "status <issue>",
		Short: "Show the background run state and recent log",
		Args:  issueArgs,
	}
	var statusRepo string
	statusCmd.Flags().StringVar(&statusRepo, "repo", "", "configured repo profile")
	statusCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(statusRepo); err != nil {
			return err
		}
		svc, err := service()
		if err != nil {
			return err
		}
		return svc.Status(statusRepo, args[0])
	}

	watchCmd := &cobra.Command{
		Use:   "watch <issue>",
		Short: "Follow the background run log",
		Args:  issueArgs,
	}
	var watchRepo string
	watchCmd.Flags().StringVar(&watchRepo, "repo", "", "configured repo profile")
	watchCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(watchRepo); err != nil {
			return err
		}
		svc, err := service()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return svc.Watch(ctx, watchRepo, args[0])
	}

	stopCmd := &cobra.Command{
		Use:   "stop <issue>",
		Short: "Stop the background run process group",
		Args:  issueArgs,
	}
	var stopRepo string
	stopCmd.Flags().StringVar(&stopRepo, "repo", "", "configured repo profile")
	stopCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(stopRepo); err != nil {
			return err
		}
		svc, err := service()
		if err != nil {
			return err
		}
		return svc.Stop(stopRepo, args[0])
	}

	resumeCmd := &cobra.Command{
		Use:   "resume <issue>",
		Short: "Reopen the ended background run in the configured resume command",
		Args:  issueArgs,
	}
	var resumeRepo string
	resumeCmd.Flags().StringVar(&resumeRepo, "repo", "", "configured repo profile")
	resumeCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(resumeRepo); err != nil {
			return err
		}
		svc, err := service()
		if err != nil {
			return err
		}
		return svc.Resume(resumeRepo, args[0])
	}

	doneCmd := &cobra.Command{
		Use:   "done <issue>",
		Short: "Remove a clean, idle managed worktree",
		Args:  issueArgs,
	}
	var doneRepo string
	doneCmd.Flags().StringVar(&doneRepo, "repo", "", "configured repo profile")
	doneCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireRepo(doneRepo); err != nil {
			return err
		}
		svc, err := service()
		if err != nil {
			return err
		}
		return svc.Done(doneRepo, args[0])
	}

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintf(out, "issue-worktree %s\n", version)
		},
	}

	superviseCmd := &cobra.Command{
		Use:    "__supervise <spec>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return run.Supervise(args[0])
		},
	}

	root.AddCommand(openCmd, statusCmd, watchCmd, stopCmd, resumeCmd, doneCmd, versionCmd, superviseCmd)
	return root
}
