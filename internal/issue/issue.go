package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
)

type Issue struct {
	Number string
	Title  string
	Labels []string
	State  string
}

var (
	tagPrefixRE = regexp.MustCompile(`^\[[A-Z]+\] *`)
	nonAlnumRE  = regexp.MustCompile(`[^a-z0-9]+`)
)

func ParseGitHubRemote(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "git@github.com:") {
		return parseRepoPath(strings.TrimPrefix(raw, "git@github.com:"))
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", false
	}
	if u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh" {
		return "", false
	}
	return parseRepoPath(u.Path)
}

func parseRepoPath(path string) (string, bool) {
	path = strings.TrimPrefix(strings.TrimSpace(path), "/")
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimSuffix(path, ".git")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	if strings.ContainsAny(path, " \t\r\n") || strings.Contains(path, "\\") {
		return "", false
	}
	return parts[0] + "/" + parts[1], true
}

func View(ctx context.Context, repository, number string) (Issue, error) {
	cmd := exec.CommandContext(ctx, "gh", "issue", "view", number, "--repo", repository, "--json", "title,labels,state")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return Issue{}, fmt.Errorf("gh issue view %s --repo %s: %w: %s", number, repository, err, msg)
		}
		return Issue{}, fmt.Errorf("gh issue view %s --repo %s: %w", number, repository, err)
	}
	var raw struct {
		Title  string `json:"title"`
		State  string `json:"state"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return Issue{}, fmt.Errorf("parse gh issue view output: %w", err)
	}
	out := Issue{Number: number, Title: raw.Title, State: raw.State}
	for _, label := range raw.Labels {
		out.Labels = append(out.Labels, label.Name)
	}
	return out, nil
}

func BranchName(issue Issue, featureLabels []string) string {
	prefix := "fix"
	for _, label := range issue.Labels {
		for _, feature := range featureLabels {
			if label == feature {
				prefix = "feat"
				break
			}
		}
		if prefix == "feat" {
			break
		}
	}
	return prefix + "/" + slug(issue.Title) + "-" + issue.Number
}

func slug(title string) string {
	s := tagPrefixRE.ReplaceAllString(title, "")
	s = strings.ToLower(s)
	s = nonAlnumRE.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	parts := strings.Split(s, "-")
	if len(parts) > 5 {
		parts = parts[:5]
	}
	return strings.Join(parts, "-")
}
