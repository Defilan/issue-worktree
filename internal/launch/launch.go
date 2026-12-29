package launch

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
)

var placeholderRE = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// Expand substitutes argv templates literally; templates never go through a shell.
func Expand(argv []string, vars map[string]string) ([]string, error) {
	out := make([]string, len(argv))
	for i, arg := range argv {
		expanded, err := ExpandText(arg, vars)
		if err != nil {
			return nil, err
		}
		out[i] = expanded
	}
	return out, nil
}

func ExpandText(text string, vars map[string]string) (string, error) {
	locs := placeholderRE.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text, nil
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 && text[start-1] == '$' {
			continue
		}
		name := text[loc[2]:loc[3]]
		value, ok := vars[name]
		if !ok {
			return "", fmt.Errorf("unknown or unavailable placeholder {%s}", name)
		}
		b.WriteString(text[last:start])
		b.WriteString(value)
		last = end
	}
	b.WriteString(text[last:])
	return b.String(), nil
}

func UsesPlaceholder(argv []string, name string) bool {
	for _, arg := range argv {
		for _, loc := range placeholderRE.FindAllStringSubmatchIndex(arg, -1) {
			if loc[0] > 0 && arg[loc[0]-1] == '$' {
				continue
			}
			if arg[loc[2]:loc[3]] == name {
				return true
			}
		}
	}
	return false
}

func FilterEnv(env []string, unset []string) []string {
	if len(unset) == 0 {
		return env
	}
	remove := make(map[string]bool, len(unset))
	for _, name := range unset {
		remove[name] = true
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			name = entry[:i]
		}
		if remove[name] {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func ExecReplace(dir string, argv []string, envUnset []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return fmt.Errorf("empty command")
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(bin, argv, FilterEnv(os.Environ(), envUnset))
}
