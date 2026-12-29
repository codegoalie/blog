package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed assets/gitsite.css
var siteCSS []byte

var templates = map[string]*template.Template{}

func init() {
	for _, name := range []string{"index", "project", "commits", "commit", "files", "file", "changelog"} {
		templates[name] = template.Must(template.ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html"))
	}
}

// page is what every template receives.
type page struct {
	Title, Canonical string
	Project          *project
	Data             any
}

type project struct {
	Project
	Base, CloneURL string // Base is "/projects/<name>/"
	Updated        time.Time
	HasFiles       bool
	HasChangelog   bool
}

type site struct {
	cfg     *Config
	git     *gitRunner
	out     string
	headers bytes.Buffer
}

// build renders the whole site beside out, then swaps it into place.
func build(cfg *Config, out string) error {
	out, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	// Do not replace a directory that something else put there.
	if entries, err := os.ReadDir(out); err == nil && len(entries) > 0 {
		if _, err := os.Stat(filepath.Join(out, "projects", "gitsite.css")); err != nil {
			return fmt.Errorf("%s is not empty and was not built by gitsite", out)
		}
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(out), ".gitsite-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	runner, err := newGitRunner(cfg, work)
	if err != nil {
		return err
	}
	s := &site{cfg: cfg, git: runner, out: filepath.Join(work, "site")}
	var projects []*project
	for _, p := range cfg.Projects {
		built, err := s.project(p, filepath.Join(work, p.Name+".git"))
		if err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		projects = append(projects, built)
	}
	if err := s.page("index", "projects/index.html", page{Title: "Projects", Canonical: "/projects/", Data: projects}); err != nil {
		return err
	}
	css := bytes.NewBuffer(bytes.Clone(siteCSS))
	if err := formatter.WriteCSS(css, style()); err != nil {
		return err
	}
	if err := s.write("projects/gitsite.css", css.Bytes()); err != nil {
		return err
	}
	if err := s.write("_headers", s.headers.Bytes()); err != nil {
		return err
	}

	old := filepath.Join(work, "old")
	if err := os.Rename(out, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(s.out, out); err != nil {
		_ = os.Rename(old, out)
		return err
	}
	return nil
}

func writeFile(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o644)
}

func (s *site) write(name string, data []byte) error {
	return writeFile(filepath.Join(s.out, filepath.FromSlash(name)), data)
}

func (s *site) page(tmpl, name string, p page) error {
	p.Canonical = s.cfg.SiteURL + p.Canonical
	var b bytes.Buffer
	if err := templates[tmpl].ExecuteTemplate(&b, "layout", p); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return s.write(name, b.Bytes())
}

type fileView struct {
	entry     treeEntry
	Name      string // last element of the repository path
	Published string // published repository path
	data      []byte
	text      bool
	PageURL   string // highlighted page, or raw for binaries
	RawURL    string
}

// Symlink is for templates.
func (f *fileView) Symlink() bool { return f.entry.Symlink() }

func (s *site) project(cp Project, clone string) (*project, error) {
	if err := s.git.clone(s.cfg.repoPath(cp.Name), clone); err != nil {
		return nil, err
	}
	dir := "projects/" + cp.Name + "/"
	p := &project{
		Project:  cp,
		Base:     "/" + dir,
		CloneURL: s.cfg.SiteURL + "/projects/" + cp.Name + ".git",
	}

	commits, err := s.git.log(clone)
	if err != nil {
		return nil, err
	}
	refs, err := s.git.refs(clone)
	if err != nil {
		return nil, err
	}
	for i := range commits {
		for _, t := range refs.Tags {
			if t.Commit == commits[i].SHA {
				commits[i].Tags = append(commits[i].Tags, strings.TrimPrefix(t.Ref, "refs/tags/"))
			}
		}
	}
	p.Updated = commits[0].CommitAt

	entries, err := s.git.tree(clone)
	if err != nil {
		return nil, err
	}
	p.HasFiles = len(entries) > 0

	published := publishedPaths(entries)
	files := map[string]*fileView{}
	dirs := map[string]string{} // repository directory -> published directory
	var ordered []*fileView
	for _, e := range entries {
		f := &fileView{entry: e, Name: path.Base(e.Path), Published: published[e.Path]}
		for src, dst := path.Dir(e.Path), path.Dir(f.Published); src != "."; src, dst = path.Dir(src), path.Dir(dst) {
			dirs[src] = dst
		}
		ordered = append(ordered, f)
		if e.Submodule() {
			continue
		}
		if f.data, err = s.git.blob(clone, e.OID); err != nil {
			return nil, err
		}
		f.text = isText(f.data)
		f.RawURL = p.Base + "raw/" + escapePath(f.Published)
		f.PageURL = f.RawURL
		if f.text {
			f.PageURL = p.Base + "files/" + escapePath(f.Published) + "/"
		}
		files[e.Path] = f
	}
	changelogFile := files["CHANGELOG.md"]
	p.HasChangelog = changelogFile != nil && changelogFile.text && !changelogFile.entry.Symlink()

	// link resolves a README link. Symlinks are never followed.
	link := func(repoPath string, image bool) string {
		if f := files[repoPath]; f != nil {
			if image {
				return f.RawURL
			}
			return f.PageURL
		}
		if d, ok := dirs[repoPath]; ok && !image {
			return p.Base + "files/#" + escapePath("dir/"+d)
		}
		return ""
	}

	s.headers.WriteString(p.Base + "raw/*\n  Content-Security-Policy: sandbox\n  X-Content-Type-Options: nosniff\n")
	for _, f := range ordered {
		if f.entry.Submodule() {
			continue
		}
		if err := s.write(dir+"raw/"+f.Published, f.data); err != nil {
			return nil, err
		}
		// Text is served as text, whatever its extension. SVG keeps its type
		// so it works as an image; the sandbox above stops its scripts. "*"
		// and ":" would be read as patterns in a _headers path.
		if f.text && !strings.EqualFold(path.Ext(f.Published), ".svg") && !strings.ContainsAny(f.RawURL, "*:") {
			fmt.Fprintf(&s.headers, "%s\n  Content-Type: text/plain; charset=utf-8\n", f.RawURL)
		}
		if !f.text {
			continue
		}
		data := struct {
			File   *fileView
			Source template.HTML
			Target string
		}{File: f}
		if f.entry.Symlink() {
			data.Target = clean(string(f.data))
		} else if data.Source, err = highlight(f.Name, f.data); err != nil {
			return nil, err
		}
		if err := s.page("file", dir+"files/"+f.Published+"/index.html", page{
			Title: clean(f.entry.Path) + " · " + p.Name, Canonical: f.PageURL, Project: p, Data: data,
		}); err != nil {
			return nil, err
		}
	}

	render := func(tmpl, name, title, url string, data any) error {
		return s.page(tmpl, dir+name, page{Title: title, Canonical: url, Project: p, Data: data})
	}

	if p.HasChangelog {
		changelog, err := markdown(changelogFile.data, "", link)
		if err != nil {
			return nil, err
		}
		if err := render("changelog", "changelog/index.html", "Changelog · "+p.Name, p.Base+"changelog/", changelog); err != nil {
			return nil, err
		}
	}

	readme, err := renderReadme(files, link)
	if err != nil {
		return nil, err
	}
	if err := render("project", "index.html", p.Name, p.Base, readme); err != nil {
		return nil, err
	}

	if err := render("commits", "commits/index.html", "Commits · "+p.Name, p.Base+"commits/", byMonth(commits)); err != nil {
		return nil, err
	}
	for _, c := range commits {
		diffs, err := s.git.diff(clone, c)
		if err != nil {
			return nil, err
		}
		data := struct {
			Commit         commit
			Files          []*fileDiff
			Added, Deleted int
		}{Commit: c, Files: diffs}
		for _, d := range diffs {
			data.Added += d.Added
			data.Deleted += d.Deleted
		}
		url := p.Base + "commit/" + c.SHA + "/"
		if err := render("commit", "commit/"+c.SHA+"/index.html", c.Subject+" · "+p.Name, url, data); err != nil {
			return nil, err
		}
	}

	if p.HasFiles {
		if err := render("files", "files/index.html", "Files · "+p.Name, p.Base+"files/", fileTree(ordered)); err != nil {
			return nil, err
		}
	}

	tarball, err := s.git.run(clone, "archive",
		"--format=tar.gz", "--prefix="+p.Name+"/", "HEAD")
	if err != nil {
		return nil, err
	}
	if err := s.write(dir+p.Name+".tar.gz", tarball); err != nil {
		return nil, err
	}
	return p, s.git.exportDumb(clone, filepath.Join(s.out, "projects", p.Name+".git"))
}

type readme struct {
	HTML  template.HTML
	Plain string
}

func renderReadme(files map[string]*fileView, link linker) (readme, error) {
	var names []string
	for name, f := range files {
		switch strings.ToLower(name) {
		case "readme.md", "readme.markdown", "readme", "readme.txt":
			if f.text && !f.entry.Symlink() {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return readme{}, nil
	}
	// Markdown first.
	sort.Slice(names, func(i, j int) bool {
		a, b := path.Ext(strings.ToLower(names[i])), path.Ext(strings.ToLower(names[j]))
		if (a == ".md") != (b == ".md") {
			return a == ".md"
		}
		return names[i] < names[j]
	})
	f := files[names[0]]
	switch strings.ToLower(path.Ext(names[0])) {
	case ".md", ".markdown":
		html, err := markdown(f.data, "", link)
		return readme{HTML: html}, err
	}
	return readme{Plain: string(f.data)}, nil
}

type month struct {
	Name    string
	Commits []commit
}

func byMonth(commits []commit) []*month {
	sorted := append([]commit(nil), commits...)
	// Stable, so commits within a month keep git's topological order.
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].CommitAt.Format("2006-01") > sorted[j].CommitAt.Format("2006-01")
	})
	var months []*month
	for _, c := range sorted {
		name := c.CommitAt.Format("January 2006")
		if len(months) == 0 || months[len(months)-1].Name != name {
			months = append(months, &month{Name: name})
		}
		m := months[len(months)-1]
		m.Commits = append(m.Commits, c)
	}
	return months
}

type node struct {
	Name, ID string
	File     *fileView // nil for directories
	Children []*node

	dirs map[string]*node
}

func fileTree(files []*fileView) *node {
	root := &node{dirs: map[string]*node{}}
	for _, f := range files {
		parts := strings.Split(f.entry.Path, "/")
		published := strings.Split(f.Published, "/")
		n := root
		for i, part := range parts[:len(parts)-1] {
			child := n.dirs[part]
			if child == nil {
				child = &node{Name: clean(part), ID: "dir/" + strings.Join(published[:i+1], "/"), dirs: map[string]*node{}}
				n.dirs[part] = child
				n.Children = append(n.Children, child)
			}
			n = child
		}
		n.Children = append(n.Children, &node{Name: clean(f.Name), File: f})
	}
	var order func(*node)
	order = func(n *node) {
		sort.SliceStable(n.Children, func(i, j int) bool {
			a, b := n.Children[i], n.Children[j]
			if (a.File == nil) != (b.File == nil) {
				return a.File == nil
			}
			return a.Name < b.Name
		})
		for _, c := range n.Children {
			order(c)
		}
	}
	order(root)
	return root
}
