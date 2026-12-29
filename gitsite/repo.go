package main

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type commit struct {
	SHA       string
	Parents   []string
	Author    string
	AuthorAt  time.Time
	Committer string
	CommitAt  time.Time
	Subject   string
	Body      string
	Tags      []string
}

func (c commit) Short() string { return c.SHA[:10] }

func (g *gitRunner) log(repo string) ([]commit, error) {
	const fields = 8
	out, err := g.run(repo, "log", "--date-order", "-z", "--no-show-signature",
		"--format=%H%x00%P%x00%an%x00%aI%x00%cn%x00%cI%x00%s%x00%b", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	// Commit data cannot contain NUL, so every commit is exactly eight fields.
	f := strings.Split(string(out), "\x00")
	var commits []commit
	for ; len(f) >= fields; f = f[fields:] {
		c := commit{
			SHA: f[0], Parents: strings.Fields(f[1]), Author: clean(f[2]),
			Committer: clean(f[4]), Subject: clean(f[6]), Body: strings.TrimRight(clean(f[7]), "\n"),
		}
		c.AuthorAt, _ = time.Parse(time.RFC3339, f[3])
		c.CommitAt, _ = time.Parse(time.RFC3339, f[5])
		commits = append(commits, c)
	}
	return commits, nil
}

type treeEntry struct {
	Mode, Type, OID string
	Size            int64
	Path            string
}

func (e treeEntry) Symlink() bool   { return e.Mode == "120000" }
func (e treeEntry) Submodule() bool { return e.Type == "commit" }

func (g *gitRunner) tree(repo string) ([]treeEntry, error) {
	out, err := g.run(repo, "ls-tree", "-r", "-z", "--long", "--full-tree", "HEAD")
	if err != nil {
		return nil, err
	}
	var entries []treeEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[3], 10, 64) // "-" for submodules
		entries = append(entries, treeEntry{Mode: f[0], Type: f[1], OID: f[2], Size: size, Path: path})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

func (g *gitRunner) blob(repo, oid string) ([]byte, error) {
	return g.run(repo, "cat-file", "blob", oid)
}

func isText(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b)
}

func clean(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }
