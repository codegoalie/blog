package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.com",
		"GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := writeFile(filepath.Join(dir, name), []byte(content)); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	root, src, config string
	unlisted          string // commit on the branch that must not be published
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	tmp := t.TempDir()
	f := fixture{root: filepath.Join(tmp, "git"), src: filepath.Join(tmp, "work"), config: filepath.Join(tmp, "projects.json")}
	w := f.src
	if err := os.MkdirAll(w, 0o755); err != nil {
		t.Fatal(err)
	}
	commit := func(msg string) {
		gitCmd(t, w, "add", "-A")
		gitCmd(t, w, "commit", "-qm", msg)
	}
	gitCmd(t, w, "init", "-q", "-b", "main")

	put(t, w, "README.md", `# Demo

[guide](docs/guide.md#intro) ![dot](img/dot.png) [folder](docs/) [log](./CHANGELOG.md)
[image page](img/dot.png) [missing](nope.md) [bad](javascript:alert(1))

<script>alert("readme")</script>
`)
	put(t, w, "CHANGELOG.md", "# Changelog\n\n- see [the guide](docs/guide.md)\n")
	put(t, w, "docs/guide.md", "# Intro\n\nhello\n")
	put(t, w, "img/dot.png", "\x89PNG\r\n\x1a\n\x00\x00binary")
	put(t, w, "page.html", "<script>alert(1)</script>\n")
	put(t, w, "odd/a #b?c 100%.txt", "awkward\n")
	put(t, w, "odd/<script>alert(2).txt", "awkward\n")
	put(t, w, "Case.txt", "upper\n")
	put(t, w, "case.txt", "lower\n")
	put(t, w, "index.html", "top level index\n")
	put(t, w, "big.js", strings.Repeat("var x = 1;\n", 60000))
	put(t, w, "old.txt", "one\ntwo\nthree\nfour\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(w, "link")); err != nil {
		t.Fatal(err)
	}
	commit("root <script>alert(3)</script>")
	gitCmd(t, w, "tag", "-a", "v1", "-m", "first")

	gitCmd(t, w, "switch", "-qc", "secret")
	put(t, w, "secret.txt", "unpublished\n")
	commit("secret work")
	gitCmd(t, w, "tag", "secret-tag")
	f.unlisted = gitCmd(t, w, "rev-parse", "HEAD")

	gitCmd(t, w, "switch", "-q", "main")
	gitCmd(t, w, "switch", "-qc", "side")
	put(t, w, "side.txt", "side\n")
	commit("side")
	gitCmd(t, w, "switch", "-q", "main")
	gitCmd(t, w, "mv", "old.txt", "new.txt")
	put(t, w, "img/dot.png", "\x89PNG\r\n\x1a\n\x00\x00changed")
	commit("rename and change binary")
	gitCmd(t, w, "merge", "-q", "--no-ff", "side", "-m", "merge side")
	gitCmd(t, w, "update-index", "--add", "--cacheinfo", "160000,"+f.unlisted+",vendor/sub")
	gitCmd(t, w, "commit", "-qm", "add submodule")
	gitCmd(t, w, "tag", "v2")

	if err := os.MkdirAll(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, f.root, "clone", "-q", "--bare", w, "demo.git")
	cfg, _ := json.Marshal(Config{SiteURL: "https://example.com", GitRoot: f.root,
		Projects: []Project{{Name: "demo", Description: "A <demo>"}}})
	put(t, tmp, "projects.json", string(cfg))
	return f
}

func TestBuildCloneAndBrowse(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out")
	// The second build replaces the first.
	for range 2 {
		if err := run([]string{"build", "-config", f.config, "-out", out}); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(out)))
	defer srv.Close()

	t.Run("clone", func(t *testing.T) {
		dir := t.TempDir()
		gitCmd(t, dir, "clone", "-q", srv.URL+"/projects/demo.git", "c")
		c := filepath.Join(dir, "c")
		gitCmd(t, c, "fsck", "--full")
		history := func(dir, rev string) string {
			shas := strings.Fields(gitCmd(t, dir, "log", "--format=%H", rev))
			slices.Sort(shas)
			return strings.Join(shas, "\n")
		}
		if got, want := history(c, "--all"), history(f.src, "main"); got != want {
			t.Errorf("history:\n%s\nwant:\n%s", got, want)
		}
		if got := gitCmd(t, c, "tag"); got != "v1\nv2" {
			t.Errorf("tags = %q", got)
		}
		if got := gitCmd(t, c, "for-each-ref", "--format=%(refname)", "refs/remotes"); got != "refs/remotes/origin/HEAD\nrefs/remotes/origin/main" {
			t.Errorf("branches = %q", got)
		}
		if exec.Command("git", "-C", c, "cat-file", "-e", f.unlisted).Run() == nil {
			t.Error("commit from the unlisted branch was published")
		}
	})

	t.Run("crawl", func(t *testing.T) {
		start, _ := url.Parse(srv.URL + "/projects/")
		queue := []*url.URL{start}
		seen := map[string]bool{}
		var missing []string
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			if seen[u.Path] {
				continue
			}
			seen[u.Path] = true
			res, err := http.Get(u.String())
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 200 {
				missing = append(missing, u.Path)
				continue
			}
			if strings.Contains(u.Path, "/raw/") || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
				continue
			}
			z := html.NewTokenizer(strings.NewReader(string(body)))
			for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
				tok := z.Token()
				if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
					continue
				}
				if tok.Data == "script" {
					t.Errorf("%s: page has a script element", u.Path)
				}
				for _, a := range tok.Attr {
					if a.Key != "href" && a.Key != "src" || tok.Data == "link" && !strings.HasPrefix(a.Val, "/projects/") {
						continue
					}
					if strings.HasPrefix(a.Val, "javascript:") {
						t.Errorf("%s: %s", u.Path, a.Val)
					}
					next, err := u.Parse(a.Val)
					// Other links under the root belong to the blog.
					if err == nil && next.Host == u.Host && strings.HasPrefix(next.Path, "/projects/") {
						next.Fragment = ""
						queue = append(queue, next)
					}
				}
			}
		}
		// Only the link that was already broken in the README.
		if !slices.Equal(missing, []string{"/projects/demo/nope.md"}) {
			t.Errorf("404s: %q", missing)
		}
		for _, want := range []string{
			"/projects/demo/changelog/",
			"/projects/demo/demo.tar.gz",
			"/projects/demo/files/docs/guide.md/",
			"/projects/demo/files/odd/a _hash_b_q_c 100%.txt/",
			"/projects/demo/files/index.html~2/",
			"/projects/demo/raw/img/dot.png",
			"/projects/demo/raw/case.txt~2",
		} {
			if !seen[want] {
				t.Errorf("never linked: %s", want)
			}
		}
	})
}
