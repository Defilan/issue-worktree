package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/defilan/issue-worktree/internal/platform"
)

func writeSpec(t *testing.T, spec SupervisorSpec) string {
	t.Helper()
	dir := t.TempDir()
	spec.StatePath = filepath.Join(dir, "runs", "demo", "1.json")
	spec.LogPath = filepath.Join(dir, "logs", "demo", "1.log")
	if spec.StartedAt.IsZero() {
		spec.StartedAt = time.Now().UTC()
	}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "spec.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSuperviseExitSuccess(t *testing.T) {
	specPath := writeSpec(t, SupervisorSpec{
		Profile: "demo", Issue: "1", Agent: "a", Branch: "fix/x", Worktree: t.TempDir(),
		Command: []string{"/bin/sh", "-c", "echo hello"},
	})
	if err := Supervise(specPath); err != nil {
		t.Fatal(err)
	}
	st, err := ReadState(filepath.Join(filepath.Dir(specPath), "runs", "demo", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateExited || st.ExitCode == nil || *st.ExitCode != 0 {
		t.Fatalf("state = %#v", st)
	}
	data, err := os.ReadFile(st.Log)
	if err != nil || !strings.Contains(string(data), "hello") {
		t.Fatalf("log = %q, %v", string(data), err)
	}
	if _, err := os.Stat(specPath); !os.IsNotExist(err) {
		t.Fatalf("spec still exists: %v", err)
	}
}

func TestSuperviseExitFailure(t *testing.T) {
	specPath := writeSpec(t, SupervisorSpec{
		Profile: "demo", Issue: "1", Agent: "a", Branch: "fix/x", Worktree: t.TempDir(),
		Command: []string{"/bin/sh", "-c", "echo bad; exit 7"},
	})
	if err := Supervise(specPath); err != nil {
		t.Fatal(err)
	}
	st, err := ReadState(filepath.Join(filepath.Dir(specPath), "runs", "demo", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateFailed || st.ExitCode == nil || *st.ExitCode != 7 {
		t.Fatalf("state = %#v", st)
	}
}

func TestSuperviseUnsetsEnv(t *testing.T) {
	t.Setenv("ISSUE_WORKTREE_SECRET", "secret")
	specPath := writeSpec(t, SupervisorSpec{
		Profile: "demo", Issue: "1", Agent: "a", Branch: "fix/x", Worktree: t.TempDir(),
		Command:  []string{"/bin/sh", "-c", "echo \"${ISSUE_WORKTREE_SECRET-unset}\""},
		EnvUnset: []string{"ISSUE_WORKTREE_SECRET"},
	})
	if err := Supervise(specPath); err != nil {
		t.Fatal(err)
	}
	st, err := ReadState(filepath.Join(filepath.Dir(specPath), "runs", "demo", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(st.Log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "unset" {
		t.Fatalf("log = %q", string(data))
	}
}

func TestStopKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("/bin/sh", "-c", "sleep 30 & wait")
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	defer func() {
		select {
		case <-waitDone:
		default:
			_ = platform.SignalGroup(pid, 9)
			<-waitDone
		}
	}()
	statePath := filepath.Join(dir, "1.json")
	st := &State{
		Profile: "demo", Issue: "1", Branch: "fix/x", Worktree: dir,
		PID: pid, PGID: pid, Log: filepath.Join(dir, "1.log"), State: StateRunning, StartedAt: time.Now().UTC(),
	}
	if err := WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	result, err := Stop(statePath, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if result != StopStopped {
		t.Fatalf("result = %v", result)
	}
	if platform.GroupAlive(pid) {
		t.Fatal("group still alive")
	}
	st, err = ReadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateStopped || st.EndedAt == nil {
		t.Fatalf("state = %#v", st)
	}
}

func TestStopNoState(t *testing.T) {
	if _, err := Stop(filepath.Join(t.TempDir(), "missing.json"), time.Second); !errors.Is(err, ErrNoState) {
		t.Fatalf("error = %v", err)
	}
}

func TestStatusOutput(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "1.log")
	if err := os.WriteFile(logPath, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "1.json")
	st := &State{
		Profile: "demo", Issue: "1", Agent: "a", Branch: "fix/x", Worktree: dir,
		PID: 0, PGID: 0, Log: logPath, State: StateExited, StartedAt: time.Now().UTC(),
	}
	if err := WriteState(statePath, st); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := Status(statePath, &b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"profile=demo", "state=exited", "(not running)", "--- log", "one\ntwo\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestExtractSession(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "1.log")
	if err := os.WriteFile(logPath, []byte("{\"type\":\"text\",\"sessionID\":\"ses_abc123\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`"sessionID":"(ses_[^"]+)"`)
	got, err := ExtractSession(logPath, re)
	if err != nil {
		t.Fatal(err)
	}
	if got != "ses_abc123" {
		t.Fatalf("session = %q", got)
	}
	if _, err := ExtractSession(logPath, nil); err == nil {
		t.Fatal("expected error without pattern")
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestWatchTailsAppendedData(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "1.log")
	if err := os.WriteFile(logPath, []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var b syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, logPath, &b)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(b.String(), "first") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("second\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	deadline = time.Now().Add(3 * time.Second)
	for !strings.Contains(b.String(), "second") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop")
	}
	if !strings.Contains(b.String(), "first") || !strings.Contains(b.String(), "second") {
		t.Fatalf("output = %q", b.String())
	}
}
