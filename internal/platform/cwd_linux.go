//go:build linux

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func ProcessesInDir(dir string) ([]int, error) {
	if _, err := os.Stat("/proc"); err != nil {
		return nil, fmt.Errorf("proc filesystem unavailable: %w", err)
	}
	want := normalizeDir(dir)
	self := os.Getpid()
	entries, err := filepath.Glob("/proc/[0-9]*/cwd")
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(entry)))
		if err != nil || pid == self {
			continue
		}
		target, err := os.Readlink(entry)
		if err != nil {
			continue
		}
		if pathWithin(target, want) {
			pids = append(pids, pid)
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
