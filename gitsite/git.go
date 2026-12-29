package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// gitRunner runs git with a private global config, so results do not depend on
// the user's settings.
type gitRunner struct{ env []string }

// newGitRunner trusts exactly the configured repositories. They belong to
// another user, and safe.directory is only honoured from a config file: -c and
// GIT_CONFIG_COUNT do not reach the upload-pack child that a clone starts.
func newGitRunner(cfg *Config, tmp string) (*gitRunner, error) {
	var b strings.Builder
	b.WriteString("[safe]\n")
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for _, p := range cfg.Projects {
		fmt.Fprintf(&b, "\tdirectory = \"%s\"\n", quote.Replace(cfg.repoPath(p.Name)))
	}
	file := filepath.Join(tmp, "gitconfig")
	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	return &gitRunner{env: append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+file,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"LC_ALL=C",
	)}, nil
}

func (g *gitRunner) run(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"--literal-pathspecs"}, args...)...)
	cmd.Dir = dir
	cmd.Env = g.env
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), nil
}

// refs describes what gets published from a repository: the default branch and
// the tags reachable from it.
type refs struct {
	Branch string // full ref name
	Head   string
	Tags   []tag
}

type tag struct{ Ref, Object, Commit string }

func (g *gitRunner) refs(repo string) (refs, error) {
	var r refs
	out, err := g.run(repo, "symbolic-ref", "HEAD")
	if err != nil {
		return r, err
	}
	r.Branch = strings.TrimSpace(string(out))
	out, err = g.run(repo, "rev-parse", "--verify", r.Branch+"^{commit}")
	if err != nil {
		return r, fmt.Errorf("default branch %s: %w", r.Branch, err)
	}
	r.Head = strings.TrimSpace(string(out))
	out, err = g.run(repo, "for-each-ref", "--merged="+r.Head,
		"--format=%(refname) %(objectname) %(*objectname)", "refs/tags")
	if err != nil {
		return r, err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		r.Tags = append(r.Tags, tag{Ref: f[0], Object: f[1], Commit: f[len(f)-1]})
	}
	return r, nil
}

// clone makes a fresh bare copy holding only the default branch and its tags.
// --no-local forces a real transfer: a plain local clone would copy every
// object in the source, including unpublished branches.
func (g *gitRunner) clone(src, dst string) error {
	r, err := g.refs(src)
	if err != nil {
		return err
	}
	url := "file://" + src
	branch := strings.TrimPrefix(r.Branch, "refs/heads/")
	if _, err := g.run("", "clone", "--quiet", "--bare", "--no-local", "--single-branch",
		"--no-tags", "--template=", "--branch", branch, url, dst); err != nil {
		return err
	}
	// --single-branch would still fetch every tag, including those that lead to
	// other branches, so fetch the reachable ones by name.
	if len(r.Tags) == 0 {
		return nil
	}
	args := []string{"fetch", "--quiet", "--no-tags", url}
	for _, t := range r.Tags {
		args = append(args, "+"+t.Ref+":"+t.Ref)
	}
	_, err = g.run(dst, args...)
	return err
}

// exportDumb writes what a dumb HTTP client needs from the clone into dst. Only
// these files are copied, so config, hooks, logs and anything else naming local
// paths stay behind.
func (g *gitRunner) exportDumb(repo, dst string) error {
	for _, args := range [][]string{
		{"-c", "pack.threads=1", "-c", "repack.writeBitmaps=false", "repack", "--quiet", "-a", "-d", "-f"},
		{"prune-packed", "--quiet"},
		{"update-server-info"},
	} {
		if _, err := g.run(repo, args...); err != nil {
			return err
		}
	}
	files := []string{"HEAD", "info/refs", "objects/info/packs"}
	for _, pattern := range []string{"objects/pack/*.pack", "objects/pack/*.idx"} {
		m, err := filepath.Glob(filepath.Join(repo, pattern))
		if err != nil {
			return err
		}
		for _, f := range m {
			rel, err := filepath.Rel(repo, f)
			if err != nil {
				return err
			}
			files = append(files, rel)
		}
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(repo, f))
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dst, f), data); err != nil {
			return err
		}
	}
	return nil
}
