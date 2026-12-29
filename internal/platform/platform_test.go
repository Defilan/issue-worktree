//go:build darwin || linux

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestDetachAndSignalGroup(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 30 & wait")
	Detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if !GroupAlive(pid) {
		t.Fatal("group not alive after start")
	}
	if err := SignalGroup(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = SignalGroup(pid, syscall.SIGKILL)
		t.Fatal("process group did not exit")
	}
	deadline := time.Now().Add(2 * time.Second)
	for GroupAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if GroupAlive(pid) {
		t.Fatal("group still alive after wait")
	}
}

func TestProcessesInDir(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("/bin/sh", "-c", "sleep 30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		pids, err := ProcessesInDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, pid := range pids {
			if pid == cmd.Process.Pid {
				found = true
			}
		}
		if found {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child pid %d not found in %v", cmd.Process.Pid, pids)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestProcessesInDirIncludesCaller(t *testing.T) {
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chdir(old)
	}()
	pids, err := ProcessesInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	self := os.Getpid()
	for _, pid := range pids {
		if pid == self {
			return
		}
	}
	t.Fatalf("caller pid %d not found in %v", self, pids)
}

func TestCopyPrompt(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(t.TempDir(), "clip")
	var name string
	switch runtime.GOOS {
	case "darwin":
		name = "pbcopy"
	case "linux":
		name = "wl-copy"
	default:
		t.Skip("unsupported platform")
	}
	script := "#!/bin/sh\n/bin/cat > \"$ISSUE_WORKTREE_CLIP\"\n"
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ISSUE_WORKTREE_CLIP", out)
	if err := CopyPrompt("hello prompt"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello prompt" {
		t.Fatalf("clipboard = %q", string(data))
	}
}
