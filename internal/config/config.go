package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

const defaultFeatureLabels = "kind/feature,enhancement"

type Config struct {
	StateDir string           `yaml:"state_dir"`
	Agents   map[string]Agent `yaml:"agents"`
	Repos    map[string]Repo  `yaml:"repos"`
}

type Agent struct {
	TUI             []string `yaml:"tui"`
	Auto            []string `yaml:"auto"`
	Resume          []string `yaml:"resume"`
	Prompt          string   `yaml:"prompt"`
	PromptClipboard bool     `yaml:"prompt_clipboard"`
	EnvUnset        []string `yaml:"env_unset"`
	SessionPattern  string   `yaml:"session_pattern"`

	sessionRE *regexp.Regexp
}

type Repo struct {
	Path           string   `yaml:"path"`
	Remote         string   `yaml:"remote"`
	Base           string   `yaml:"base"`
	WorktreeRoot   string   `yaml:"worktree_root"`
	WorktreePrefix string   `yaml:"worktree_prefix"`
	SharedBin      string   `yaml:"shared_bin"`
	Exclude        []string `yaml:"exclude"`
	FeatureLabels  []string `yaml:"feature_labels"`
	Repository     string   `yaml:"repository"`
	Agent          string   `yaml:"agent"`
	DefaultMode    string   `yaml:"default_mode"`
}

func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "issue-worktree", "config.yaml"), nil
	}
	return filepath.Join(home, ".config", "issue-worktree", "config.yaml"), nil
}

func DefaultStateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "issue-worktree"), nil
	}
	return filepath.Join(home, ".local", "state", "issue-worktree"), nil
}

// Load rejects unknown config fields; paths resolve from the config directory except ~.
func Load(path string) (*Config, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("load config %s: %w", absPath, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("load config %s: multiple YAML documents are not supported", absPath)
		}
		return nil, fmt.Errorf("load config %s: %w", absPath, err)
	}
	if err := cfg.normalize(filepath.Dir(absPath)); err != nil {
		return nil, fmt.Errorf("config %s: %w", absPath, err)
	}
	return &cfg, nil
}

func (c *Config) normalize(configDir string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if c.StateDir == "" {
		def, err := DefaultStateDir()
		if err != nil {
			return err
		}
		c.StateDir = def
	} else {
		c.StateDir = expandPath(c.StateDir, configDir, home)
	}
	if len(c.Repos) == 0 {
		return errors.New("no repos configured")
	}
	if c.Agents == nil {
		c.Agents = map[string]Agent{}
	}
	for name := range c.Agents {
		if !validName(name) {
			return fmt.Errorf("invalid agent name %q", name)
		}
	}
	for name, repo := range c.Repos {
		if !validName(name) {
			return fmt.Errorf("invalid repo name %q", name)
		}
		normalized, err := normalizeRepo(repo, name, configDir, home, c.Agents)
		if err != nil {
			return fmt.Errorf("repo %q: %w", name, err)
		}
		c.Repos[name] = normalized
	}
	for name, agent := range c.Agents {
		normalized, err := normalizeAgent(agent)
		if err != nil {
			return fmt.Errorf("agent %q: %w", name, err)
		}
		c.Agents[name] = normalized
	}
	return nil
}

func normalizeRepo(repo Repo, name, configDir, home string, agents map[string]Agent) (Repo, error) {
	if strings.TrimSpace(repo.Path) == "" {
		return repo, errors.New("path is required")
	}
	repo.Path = expandPath(repo.Path, configDir, home)
	if repo.Remote == "" {
		repo.Remote = "origin"
	}
	if strings.ContainsAny(repo.Remote, " \t\r\n") || strings.HasPrefix(repo.Remote, "-") {
		return repo, fmt.Errorf("invalid remote %q", repo.Remote)
	}
	if repo.Base == "" {
		repo.Base = "main"
	}
	if strings.ContainsAny(repo.Base, " \t\r\n") || strings.HasPrefix(repo.Base, "-") {
		return repo, fmt.Errorf("invalid base branch %q", repo.Base)
	}
	if repo.WorktreeRoot == "" {
		repo.WorktreeRoot = filepath.Dir(repo.Path)
	} else {
		repo.WorktreeRoot = expandPath(repo.WorktreeRoot, configDir, home)
	}
	if repo.WorktreePrefix == "" {
		repo.WorktreePrefix = filepath.Base(repo.Path) + "-wt-"
	}
	if repo.WorktreePrefix == "" || strings.ContainsAny(repo.WorktreePrefix, "/\\\x00\r\n") {
		return repo, fmt.Errorf("invalid worktree_prefix %q", repo.WorktreePrefix)
	}
	if repo.SharedBin != "" {
		repo.SharedBin = expandPath(repo.SharedBin, configDir, home)
		if strings.ContainsAny(repo.SharedBin, "\x00\r\n") {
			return repo, errors.New("invalid shared_bin")
		}
	}
	if repo.Exclude == nil {
		repo.Exclude = []string{}
	}
	for _, entry := range repo.Exclude {
		if entry == "" || strings.ContainsAny(entry, "\r\n") {
			return repo, fmt.Errorf("invalid exclude entry %q", entry)
		}
	}
	if repo.FeatureLabels == nil {
		repo.FeatureLabels = strings.Split(defaultFeatureLabels, ",")
	}
	for _, label := range repo.FeatureLabels {
		if label == "" || strings.ContainsAny(label, "\r\n") {
			return repo, fmt.Errorf("invalid feature label %q", label)
		}
	}
	if repo.Repository != "" {
		if !validRepository(repo.Repository) {
			return repo, fmt.Errorf("repository must be owner/repo, got %q", repo.Repository)
		}
	}
	if repo.DefaultMode == "" {
		repo.DefaultMode = "none"
	}
	switch repo.DefaultMode {
	case "none", "tui", "auto":
	default:
		return repo, fmt.Errorf("default_mode must be none, tui, or auto, got %q", repo.DefaultMode)
	}
	if repo.Agent != "" {
		if _, ok := agents[repo.Agent]; !ok {
			return repo, fmt.Errorf("unknown agent %q", repo.Agent)
		}
	}
	if repo.DefaultMode != "none" && repo.Agent == "" {
		return repo, fmt.Errorf("default_mode %q requires agent", repo.DefaultMode)
	}
	return repo, nil
}

func normalizeAgent(agent Agent) (Agent, error) {
	for name, argv := range map[string][]string{
		"tui": agent.TUI, "auto": agent.Auto, "resume": agent.Resume,
	} {
		if len(argv) == 0 {
			continue
		}
		if argv[0] == "" {
			return agent, fmt.Errorf("%s command is empty", name)
		}
		for _, arg := range argv {
			if strings.ContainsRune(arg, 0) {
				return agent, fmt.Errorf("%s command contains NUL", name)
			}
		}
	}
	if strings.ContainsRune(agent.Prompt, 0) {
		return agent, errors.New("prompt contains NUL")
	}
	for _, name := range agent.EnvUnset {
		if name == "" || strings.ContainsAny(name, "=\x00\r\n") {
			return agent, fmt.Errorf("invalid env_unset entry %q", name)
		}
	}
	if agent.SessionPattern != "" {
		re, err := regexp.Compile(agent.SessionPattern)
		if err != nil {
			return agent, fmt.Errorf("invalid session_pattern: %w", err)
		}
		if re.NumSubexp() < 1 {
			return agent, errors.New("session_pattern must contain a capturing group")
		}
		agent.sessionRE = re
	}
	return agent, nil
}

func (a Agent) SessionRegexp() *regexp.Regexp {
	return a.sessionRE
}

func expandPath(value, configDir, home string) string {
	if value == "~" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(value, "~/") {
		return filepath.Clean(filepath.Join(home, value[2:]))
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Clean(filepath.Join(configDir, value))
}

func validName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validRepository(value string) bool {
	parts := strings.Split(value, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	return !strings.ContainsAny(value, " \t\r\n")
}
