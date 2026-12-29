package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Config struct {
	SiteURL  string    `json:"site_url"`
	GitRoot  string    `json:"git_root"`
	Projects []Project `json:"projects"`

	raw []byte
}

// Project is one published repository. Repositories that are not listed are
// never read.
type Project struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

var validName = regexp.MustCompile(`^[a-z0-9_-][a-z0-9._-]*$`)

func loadConfig(file, rootOverride string) (*Config, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c := &Config{raw: raw}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if rootOverride != "" {
		c.GitRoot = rootOverride
	}
	if c.SiteURL == "" || c.GitRoot == "" {
		return nil, errors.New("config: site_url and git_root are required")
	}
	c.SiteURL = strings.TrimRight(c.SiteURL, "/")
	if c.GitRoot, err = filepath.Abs(c.GitRoot); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, p := range c.Projects {
		// "x.git" and "gitsite.css" would collide with other outputs.
		if !validName.MatchString(p.Name) || strings.HasSuffix(p.Name, ".git") || p.Name == "gitsite.css" {
			return nil, fmt.Errorf("config: invalid project name %q", p.Name)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("config: duplicate project %q", p.Name)
		}
		seen[p.Name] = true
	}
	return c, nil
}

func (c *Config) repoPath(name string) string {
	return filepath.Join(c.GitRoot, name+".git")
}
