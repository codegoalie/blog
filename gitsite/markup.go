package main

import (
	"bytes"
	"html/template"
	"net/url"
	"path"
	"strings"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const maxHighlight = 200 << 10

var formatter = chromahtml.New(
	chromahtml.WithClasses(true),
	chromahtml.WithLineNumbers(true),
	chromahtml.WithLinkableLineNumbers(true, "L"),
	chromahtml.TabWidth(4),
)

func style() *chroma.Style { return styles.Get("onedark") }

// highlight renders source with line anchors. Large files stay plain text.
// Chroma escapes its input, so the result is safe to embed.
func highlight(name string, src []byte) (template.HTML, error) {
	lexer := lexers.Fallback
	if len(src) <= maxHighlight {
		if l := lexers.Match(name); l != nil {
			lexer = chroma.Coalesce(l)
		}
	}
	tokens, err := lexer.Tokenise(nil, string(src))
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := formatter.Format(&b, style(), tokens); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

// linker returns the site URL for a repository path, or "" if it does not
// exist. image asks for the file itself rather than its page.
type linker func(repoPath string, image bool) string

type rewriteLinks struct {
	dir  string
	link linker
}

func (r rewriteLinks) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			n.Destination = r.rewrite(n.Destination, false)
		case *ast.Image:
			n.Destination = r.rewrite(n.Destination, true)
		}
		return ast.WalkContinue, nil
	})
}

func (r rewriteLinks) rewrite(dest []byte, image bool) []byte {
	u, err := url.Parse(string(dest))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return dest
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") { // "/x" means the repository root
		p = path.Join(r.dir, p)
	}
	p = strings.Trim(path.Clean("/"+p), "/")
	target := r.link(p, image)
	if target == "" {
		return dest
	}
	if u.Fragment != "" && !strings.Contains(target, "#") {
		target += "#" + u.EscapedFragment()
	}
	return []byte(target)
}

// markdown renders GitHub flavoured markdown. Raw HTML and dangerous URL
// schemes are dropped, because goldmark's unsafe mode is off.
func markdown(src []byte, dir string, link linker) (template.HTML, error) {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(util.Prioritized(rewriteLinks{dir, link}, 100)),
		),
	)
	var b bytes.Buffer
	if err := md.Convert([]byte(clean(string(src))), &b); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}
