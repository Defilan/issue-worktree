package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/defilan/issue-worktree/internal/launch"
	"github.com/defilan/issue-worktree/internal/platform"
)

const (
	StateStarting = "starting"
	StateRunning  = "running"
	StateExited   = "exited"
	StateFailed   = "failed"
	StateStopped  = "stopped"
)

var ErrNoState = errors.New("no background run recorded")

type State struct {
	Profile    string     `json:"profile"`
	Issue      string     `json:"issue"`
	Agent      string     `json:"agent"`
	Repository string     `json:"repository,omitempty"`
	Branch     string     `json:"branch"`
	Worktree   string     `json:"worktree"`
	PID        int        `json:"pid"`
	PGID       int        `json:"pgid"`
	Log        string     `json:"log"`
	State      string     `json:"state"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

type SupervisorSpec struct {
	StatePath  string    `json:"state_path"`
	LogPath    string    `json:"log_path"`
	Profile    string    `json:"profile"`
	Issue      string    `json:"issue"`
	Agent      string    `json:"agent"`
	Repository string    `json:"repository,omitempty"`
	Branch     string    `json:"branch"`
	Worktree   string    `json:"worktree"`
	Command    []string  `json:"command"`
	EnvUnset   []string  `json:"env_unset,omitempty"`
	StartedAt  time.Time `json:"started_at"`
}

type StartOptions struct {
	SelfPath   string
	StatePath  string
	LogPath    string
	Profile    string
	Issue      string
	Agent      string
	Repository string
	Branch     string
	Worktree   string
	Command    []string
	EnvUnset   []string
}

type StopResult int

const (
	StopNotRunning StopResult = iota
	StopStopped
	StopStillRunning
)

func StatePath(stateDir, profile, issue string) string {
	return filepath.Join(stateDir, "runs", profile, issue+".json")
}

func LogPath(stateDir, profile, issue string) string {
	return filepath.Join(stateDir, "logs", profile, issue+".log")
}

func IsAlive(st *State) bool {
	if st == nil {
		return false
	}
	if platform.ProcessAlive(st.PID) {
		return true
	}
	return st.PGID > 0 && platform.GroupAlive(st.PGID)
}

func ReadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNoState
		}
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("read state %s: %w", path, err)
	}
	return &st, nil
}

func WriteState(path string, st *State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func Start(opts StartOptions) (*State, error) {
	if len(opts.Command) == 0 || opts.Command[0] == "" {
		return nil, errors.New("auto command is empty")
	}
	if opts.SelfPath == "" {
		return nil, errors.New("supervisor executable path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(opts.StatePath), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(opts.LogPath), 0o700); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(opts.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := logFile.Close(); err != nil {
		return nil, err
	}
	spec := SupervisorSpec{
		StatePath:  opts.StatePath,
		LogPath:    opts.LogPath,
		Profile:    opts.Profile,
		Issue:      opts.Issue,
		Agent:      opts.Agent,
		Repository: opts.Repository,
		Branch:     opts.Branch,
		Worktree:   opts.Worktree,
		Command:    opts.Command,
		EnvUnset:   opts.EnvUnset,
		StartedAt:  time.Now().UTC(),
	}
	specFile, err := os.CreateTemp(filepath.Dir(opts.StatePath), ".spec-*")
	if err != nil {
		return nil, err
	}
	specPath := specFile.Name()
	if err := specFile.Chmod(0o600); err != nil {
		specFile.Close()
		os.Remove(specPath)
		return nil, err
	}
	data, err := json.Marshal(spec)
	if err != nil {
		specFile.Close()
		os.Remove(specPath)
		return nil, err
	}
	if _, err := specFile.Write(data); err != nil {
		specFile.Close()
		os.Remove(specPath)
		return nil, err
	}
	if err := specFile.Close(); err != nil {
		os.Remove(specPath)
		return nil, err
	}
	cmd := exec.Command(opts.SelfPath, "__supervise", specPath)
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		os.Remove(specPath)
		return nil, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := ReadState(opts.StatePath)
		if err == nil && st.PID == pid {
			if st.State == StateFailed {
				return st, fmt.Errorf("auto command failed to start: %s", st.Error)
			}
			return st, nil
		}
		if err != nil && !errors.Is(err, ErrNoState) {
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = platform.SignalGroup(pid, syscall.SIGTERM)
			return nil, fmt.Errorf("supervisor did not record state at %s", opts.StatePath)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Supervise makes the supervisor a session leader; the target inherits that process group; stop signals the group.
func Supervise(specPath string) error {
	data, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	_ = os.Remove(specPath)
	var spec SupervisorSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return fmt.Errorf("read supervisor spec: %w", err)
	}
	pid := platform.Self()
	pgid := platform.CurrentPGID()
	st := &State{
		Profile:    spec.Profile,
		Issue:      spec.Issue,
		Agent:      spec.Agent,
		Repository: spec.Repository,
		Branch:     spec.Branch,
		Worktree:   spec.Worktree,
		PID:        pid,
		PGID:       pgid,
		Log:        spec.LogPath,
		State:      StateRunning,
		StartedAt:  spec.StartedAt,
	}
	if st.StartedAt.IsZero() {
		st.StartedAt = time.Now().UTC()
	}
	if err := WriteState(spec.StatePath, st); err != nil {
		return err
	}
	fail := func(err error) error {
		now := time.Now().UTC()
		st.State = StateFailed
		st.Error = err.Error()
		st.EndedAt = &now
		if werr := WriteState(spec.StatePath, st); werr != nil {
			return werr
		}
		return nil
	}
	if len(spec.Command) == 0 || spec.Command[0] == "" {
		return fail(errors.New("auto command is empty"))
	}
	if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o700); err != nil {
		return fail(err)
	}
	logFile, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fail(err)
	}
	defer logFile.Close()
	cmd := exec.Command(spec.Command[0], spec.Command[1:]...)
	cmd.Dir = spec.Worktree
	cmd.Env = launch.FilterEnv(os.Environ(), spec.EnvUnset)
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	waitErr := cmd.Wait()
	now := time.Now().UTC()
	st.EndedAt = &now
	if waitErr == nil {
		code := 0
		st.State = StateExited
		st.ExitCode = &code
	} else {
		st.State = StateFailed
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			if code := exitErr.ExitCode(); code >= 0 {
				st.ExitCode = &code
			} else {
				if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					code := 128 + int(ws.Signal())
					st.ExitCode = &code
					st.Error = "signal: " + ws.Signal().String()
				} else {
					st.Error = exitErr.Error()
				}
			}
		} else {
			st.Error = waitErr.Error()
		}
	}
	return WriteState(spec.StatePath, st)
}

func Stop(statePath string, timeout time.Duration) (StopResult, error) {
	st, err := ReadState(statePath)
	if err != nil {
		return StopNotRunning, err
	}
	if !IsAlive(st) {
		return StopNotRunning, nil
	}
	pgid := st.PGID
	if pgid <= 0 {
		pgid = st.PID
	}
	if err := platform.SignalGroup(pgid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return StopStillRunning, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if !platform.GroupAlive(pgid) {
			now := time.Now().UTC()
			st.State = StateStopped
			st.EndedAt = &now
			if err := WriteState(statePath, st); err != nil {
				return StopStopped, err
			}
			return StopStopped, nil
		}
		if time.Now().After(deadline) {
			return StopStillRunning, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func Status(statePath string, out io.Writer) error {
	st, err := ReadState(statePath)
	if err != nil {
		return err
	}
	alive := IsAlive(st)
	fmt.Fprintf(out, "profile=%s\n", st.Profile)
	fmt.Fprintf(out, "issue=%s\n", st.Issue)
	fmt.Fprintf(out, "agent=%s\n", st.Agent)
	fmt.Fprintf(out, "branch=%s\n", st.Branch)
	fmt.Fprintf(out, "worktree=%s\n", st.Worktree)
	fmt.Fprintf(out, "pid=%d\n", st.PID)
	fmt.Fprintf(out, "pgid=%d\n", st.PGID)
	fmt.Fprintf(out, "log=%s\n", st.Log)
	fmt.Fprintf(out, "state=%s\n", st.State)
	if st.ExitCode != nil {
		fmt.Fprintf(out, "exit_code=%d\n", *st.ExitCode)
	}
	if st.Error != "" {
		fmt.Fprintf(out, "error=%s\n", st.Error)
	}
	fmt.Fprintf(out, "started=%s\n", st.StartedAt.Format(time.RFC3339))
	if st.EndedAt != nil {
		fmt.Fprintf(out, "ended=%s\n", st.EndedAt.Format(time.RFC3339))
	}
	if alive {
		fmt.Fprintln(out, "(running)")
	} else {
		fmt.Fprintln(out, "(not running)")
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "--- log")
	if data, err := os.ReadFile(st.Log); err == nil {
		_, _ = out.Write(lastNLines(data, 20))
		if len(data) > 0 && data[len(data)-1] != '\n' {
			fmt.Fprintln(out)
		}
	}
	return nil
}

func Watch(ctx context.Context, logPath string, out io.Writer) error {
	var offset int64
	if data, err := os.ReadFile(logPath); err == nil {
		_, _ = out.Write(lastNLines(data, 40))
		offset = int64(len(data))
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			info, err := os.Stat(logPath)
			if err != nil {
				continue
			}
			if info.Size() < offset {
				offset = 0
			}
			if info.Size() == offset {
				continue
			}
			f, err := os.Open(logPath)
			if err != nil {
				continue
			}
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				f.Close()
				continue
			}
			n, _ := io.Copy(out, f)
			f.Close()
			offset += n
		}
	}
}

func ExtractSession(logPath string, re *regexp.Regexp) (string, error) {
	if re == nil {
		return "", errors.New("session_pattern is not configured")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "", err
	}
	match := re.FindSubmatch(data)
	if match == nil || len(match) < 2 || len(match[1]) == 0 {
		return "", fmt.Errorf("session pattern not found in %s", logPath)
	}
	return string(match[1]), nil
}

func lastNLines(data []byte, n int) []byte {
	if n <= 0 || len(data) == 0 {
		return nil
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return bytes.Join(lines, nil)
}

func QuoteCommand(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = fmt.Sprintf("%q", arg)
	}
	return strings.Join(parts, " ")
}
