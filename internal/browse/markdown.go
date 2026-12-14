package browse

import (
	"bytes"
	"net/url"
	"path"
	"strings"

	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// renderMarkdown renders a Markdown file as HTML. Raw HTML in the file is
// left out (goldmark's default), so a README can't put scripts in the page.
func renderMarkdown(repo, file string, src []byte) (string, error) {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(
				util.Prioritized(linkResolver{repo: repo, file: file}, 100),
				util.Prioritized(plainAutoLinks{}, 200),
			),
		),
		goldmark.WithRendererOptions(
			renderer.WithNodeRenderers(util.Prioritized(codeBlockRenderer{}, 100)),
		),
	)
	var buf bytes.Buffer
	if err := md.Convert(src, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// plainAutoLinks turns an autolink such as <javascript:alert(1)> into text
// unless it's a web or email address, because goldmark checks the URLs of
// links and images but not of autolinks.
type plainAutoLinks struct{}

func (plainAutoLinks) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var unsafe []*ast.AutoLink
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.AutoLink); ok && entering && !isWebOrEmail(l, src) {
			unsafe = append(unsafe, l)
		}
		return ast.WalkContinue, nil
	})
	for _, l := range unsafe {
		l.Parent().ReplaceChild(l.Parent(), l, ast.NewString(l.Label(src)))
	}
}

func isWebOrEmail(l *ast.AutoLink, src []byte) bool {
	if l.AutoLinkType == ast.AutoLinkEmail {
		return true
	}
	u := strings.ToLower(string(l.URL(src)))
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "mailto:")
}

// headingIDPrefix starts every heading's ID, so a heading such as "Finder"
// can't take the ID of one of the page's own elements.
const headingIDPrefix = "md-"

// isLineAnchor reports whether a fragment names a line, such as L40.
func isLineAnchor(frag string) bool {
	digits, ok := strings.CutPrefix(frag, "L")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// linkResolver points relative links at the same repo's files in the
// browser, and relative images at their bytes.
type linkResolver struct {
	repo string
	file string
}

func (t linkResolver) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			if id, ok := n.AttributeString("id"); ok {
				if b, ok := id.([]byte); ok {
					n.SetAttributeString("id", []byte(headingIDPrefix+string(b)))
				}
			}
		case *ast.Link:
			if frag, ok := strings.CutPrefix(string(n.Destination), "#"); ok && !isLineAnchor(frag) {
				n.Destination = []byte("#" + headingIDPrefix + frag)
			} else if p, frag, ok := t.repoPath(string(n.Destination)); ok {
				n.Destination = []byte(filePageURL(t.repo, p) + frag)
			}
		case *ast.Image:
			if p, _, ok := t.repoPath(string(n.Destination)); ok {
				n.Destination = []byte(rawURL(t.repo, p))
			}
		}
		return ast.WalkContinue, nil
	})
}

// repoPath resolves a relative link to a path in the repo, as GitHub does:
// a leading slash means the repo's top folder.
func (t linkResolver) repoPath(dest string) (p, fragment string, ok bool) {
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") {
		return "", "", false
	}
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "", "", false
	}
	if u.Fragment != "" {
		fragment = "#" + u.Fragment
		if !isLineAnchor(u.Fragment) {
			fragment = "#" + headingIDPrefix + u.Fragment
		}
	}
	if strings.HasPrefix(u.Path, "/") {
		p = path.Clean(strings.TrimPrefix(u.Path, "/"))
	} else {
		p = path.Join(path.Dir(t.file), u.Path)
	}
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", "", false
	}
	return p, fragment, true
}

func filePageURL(repo, p string) string {
	return "/" + escapeSegments(repo) + "/-/" + escapeSegments(p)
}

func rawURL(repo, p string) string {
	return "/_/api/raw?" + url.Values{"repo": {repo}, "path": {p}}.Encode()
}

func escapeSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// codeBlockRenderer highlights fenced code blocks with chroma, using the
// same classes as highlighted files.
type codeBlockRenderer struct{}

func (codeBlockRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, renderCodeBlock)
}

func renderCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.FencedCodeBlock)
	var code bytes.Buffer
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		code.Write(seg.Value(source))
	}
	lexer := lexers.Fallback
	if lang := string(n.Language(source)); lang != "" {
		if l := lexers.Get(lang); l != nil {
			lexer = l
		}
	}
	html, err := highlight(lexer, code.String(), formatter(false, 1))
	if err != nil {
		return ast.WalkStop, err
	}
	w.WriteString(html)
	return ast.WalkSkipChildren, nil
}
