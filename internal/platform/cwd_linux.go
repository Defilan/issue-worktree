//go:build linux

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func ProcessesInDir(dir string) ([]int, error) {
	if _, err := os.Stat("/proc"); err != nil {
		return nil, fmt.Errorf("proc filesystem unavailable: %w", err)
	}
	if err := checkProcVisibility(); err != nil {
		return nil, err
	}
	want := normalizeDir(dir)
	uid := os.Getuid()
	entries, err := filepath.Glob("/proc/[0-9]*/cwd")
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(entry)))
		if err != nil {
			continue
		}
		procDir := filepath.Join("/proc", strconv.Itoa(pid))
		info, err := os.Stat(procDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("inspect %s: %w", procDir, err)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil, fmt.Errorf("inspect %s: missing stat owner", procDir)
		}
		if int(st.Uid) != uid {
			continue
		}
		target, err := os.Readlink(entry)
		if err != nil {
			if os.IsNotExist(err) || os.IsPermission(err) {
				continue
			}
			return nil, fmt.Errorf("inspect pid %d cwd: %w", pid, err)
		}
		if pathWithin(target, want) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func checkProcVisibility() error {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return fmt.Errorf("read /proc/mounts: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[1] != "/proc" {
			continue
		}
		for _, opt := range strings.Split(fields[3], ",") {
			if opt == "hidepid" || (strings.HasPrefix(opt, "hidepid=") && opt != "hidepid=0") {
				return fmt.Errorf("proc mounted with %s; cannot inspect all process directories", opt)
			}
		}
	}
	return nil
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
