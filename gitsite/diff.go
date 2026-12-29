package main

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

	maxDiffBlob  = 256 << 10 // either side of a file
	maxDiffPatch = 128 << 10
)

type fileDiff struct {
	OldPath, Path  string
	Status         string // git's status letter: A, D, M, R, T
	Added, Deleted int
	Binary         bool
	Note           string // why there are no lines
	Lines          []diffLine

	oids, modes [2]string
}

func (f fileDiff) Renamed() bool { return f.OldPath != f.Path }

type diffLine struct{ Class, Text string }

// diff compares a commit with its first parent, or with the empty tree.
func (g *gitRunner) diff(repo string, c commit) ([]*fileDiff, error) {
	base := emptyTree
	if len(c.Parents) > 0 {
		base = c.Parents[0]
	}
	common := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "-M"}
	with := func(args ...string) ([]byte, error) {
		return g.run(repo, append(append([]string{}, common...), args...)...)
	}

	out, err := with("--raw", "-z", "--no-abbrev", base, c.SHA, "--")
	if err != nil {
		return nil, err
	}
	var files []*fileDiff
	byPath := map[string]*fileDiff{}
	for f := strings.Split(string(out), "\x00"); len(f) >= 2; {
		meta := strings.Fields(strings.TrimPrefix(f[0], ":"))
		if len(meta) != 5 {
			return nil, fmt.Errorf("unexpected diff record %q", f[0])
		}
		d := &fileDiff{Status: meta[4][:1], OldPath: f[1], Path: f[1],
			modes: [2]string{meta[0], meta[1]}, oids: [2]string{meta[2], meta[3]}}
		f = f[2:]
		if d.Status == "R" || d.Status == "C" {
			d.Path, f = f[0], f[1:]
		}
		files = append(files, d)
		byPath[d.Path] = d
	}

	out, err = with("--numstat", "-z", base, c.SHA, "--")
	if err != nil {
		return nil, err
	}
	for f := strings.Split(string(out), "\x00"); len(f) > 0; {
		rec := strings.SplitN(f[0], "\t", 3)
		f = f[1:]
		if len(rec) != 3 {
			continue
		}
		path := rec[2]
		if path == "" && len(f) >= 2 { // rename: old and new paths follow
			path, f = f[1], f[2:]
		}
		d := byPath[path]
		if d == nil {
			continue
		}
		d.Binary = rec[0] == "-"
		d.Added, _ = strconv.Atoi(rec[0])
		d.Deleted, _ = strconv.Atoi(rec[1])
	}

	for _, d := range files {
		switch {
		case d.modes[0] == "160000" || d.modes[1] == "160000":
			d.Note = "Submodule change."
		case d.Binary:
			d.Note = "Binary file."
		default:
			large, err := g.anyBlobOver(repo, maxDiffBlob, d.oids[:]...)
			if err != nil {
				return nil, err
			}
			if large {
				d.Note = "Diff omitted: file is too large to show."
				continue
			}
			paths := []string{base, c.SHA, "--", d.OldPath}
			if d.Renamed() {
				paths = append(paths, d.Path)
			}
			patch, err := with(paths...)
			if err != nil {
				return nil, err
			}
			if len(patch) > maxDiffPatch {
				d.Note = "Diff omitted: change is too large to show."
				continue
			}
			d.Lines = parsePatch(string(patch))
			if len(d.Lines) == 0 {
				d.Note = "No content changes."
			}
		}
	}
	return files, nil
}

func (g *gitRunner) anyBlobOver(repo string, max int64, oids ...string) (bool, error) {
	for _, oid := range oids {
		if strings.Trim(oid, "0") == "" { // added or deleted side
			continue
		}
		out, err := g.run(repo, "cat-file", "-s", oid)
		if err != nil {
			return false, err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			return false, err
		}
		if n > max {
			return true, nil
		}
	}
	return false, nil
}

// parsePatch drops the header lines and classes the hunks for colouring.
func parsePatch(patch string) []diffLine {
	var lines []diffLine
	inHunk := false
	for _, l := range strings.Split(strings.TrimSuffix(clean(patch), "\n"), "\n") {
		class := ""
		switch {
		case strings.HasPrefix(l, "@@"):
			inHunk, class = true, "hunk"
		case strings.HasPrefix(l, "diff --git "):
			inHunk = false // a type change is printed as two diffs
		case !inHunk:
		case strings.HasPrefix(l, "+"):
			class = "add"
		case strings.HasPrefix(l, "-"):
			class = "del"
		}
		if inHunk {
			lines = append(lines, diffLine{class, l})
		}
	}
	return lines
}
