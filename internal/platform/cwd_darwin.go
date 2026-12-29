//go:build darwin

package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func ProcessesInDir(dir string) ([]int, error) {
	lsof := "/usr/sbin/lsof"
	if _, err := os.Stat(lsof); err != nil {
		found, err := exec.LookPath("lsof")
		if err != nil {
			return nil, fmt.Errorf("lsof not found: %w", err)
		}
		lsof = found
	}
	cmd := exec.Command(lsof, "-d", "cwd", "-Fn")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("lsof: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("lsof: %w", err)
	}
	want := normalizeDir(dir)
	self := os.Getpid()
	var pids []int
	current := 0
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "p") {
			pid, err := strconv.Atoi(strings.TrimPrefix(line, "p"))
			if err != nil {
				current = 0
			} else {
				current = pid
			}
			continue
		}
		if current == 0 || current == self || !strings.HasPrefix(line, "n") {
			continue
		}
		if pathWithin(strings.TrimPrefix(line, "n"), want) {
			pids = append(pids, current)
		}
	}
	return pids, nil
}

func normalizeDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func pathWithin(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	path = filepath.Clean(path)
	if path == dir {
		return true
	}
	return strings.HasPrefix(path, dir+string(os.PathSeparator))
}
