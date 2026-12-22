// Package htmlview builds a static, read-only representation of a stored report.
package htmlview

import (
	"context"
	"html/template"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"golang.org/x/net/html"
)

const MaxBytes = 1 << 20

func Supported(k *core.Kernel, repo domain.Repository) bool {
	if repo.Type != domain.RepoTypeHosted || k.Formats() == nil {
		return false
	}
	d, ok := k.Formats().Get(repo.Format)
	return ok && d.Descriptor().Capabilities.HostedHTMLReports
}

func IsReport(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return ext == ".html" || ext == ".htm"
}

type Report struct {
	Fragment template.HTML
	SHA256   string
}

// Read reuses the exact protocol scope and download policy, including quarantine.
// Only an actual GET counts as a download for idle retention rules.
func Read(ctx context.Context, k *core.Kernel, repo domain.Repository, name string, record bool) (Report, error) {
	if !auth.ValidResourcePath(name) || path.Clean(name) != name || strings.HasPrefix(name, "/") || !IsReport(name) {
		return Report{}, domain.InvalidInput("invalid report path")
	}
	if err := k.Auth().AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead, k.AssetScope(repo, name, nil)); err != nil {
		return Report{}, err
	}
	if !Supported(k, repo) {
		return Report{}, domain.InvalidInput("HTML reports unavailable for this repository")
	}
	ctx = k.ProtocolAssetContext(ctx, repo, name)
	a, rc, err := k.GetAsset(ctx, repo, name)
	if err != nil {
		return Report{}, err
	}
	defer rc.Close()
	if a.SizeBytes > MaxBytes {
		return Report{}, domain.InvalidInput("HTML reports cannot exceed 1 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(rc, MaxBytes+1))
	if err != nil || int64(len(b)) != a.SizeBytes {
		return Report{}, domain.StorageError("incomplete report", err)
	}
	fragment, err := render(string(b))
	if err != nil {
		return Report{}, err
	}
	if record && ctx.Err() == nil {
		_ = k.Store().RecordAssetDownload(ctx, a.ID)
	}
	return Report{Fragment: fragment, SHA256: a.SHA256}, nil
}

// Reconstruct only literal structural tags and escaped text. No input attributes,
// URLs, CSS, foreign markup, forms or active elements are copied to the output.
func render(raw string) (template.HTML, error) {
	if !utf8.ValidString(raw) || strings.IndexByte(raw, 0) >= 0 {
		return "", domain.InvalidInput("expected a UTF-8 HTML report")
	}
	z := html.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	var skip string
	var visible bool
	var stack []string
	closeTo := func(n int) {
		for len(stack) > n {
			i := len(stack) - 1
			b.WriteString("</" + stack[i] + ">")
			stack = stack[:i]
		}
	}
	for n := 0; n < 100000; n++ {
		kind := z.Next()
		if kind == html.ErrorToken {
			if z.Err() != io.EOF {
				return "", domain.InvalidInput("invalid HTML report")
			}
			if !visible {
				return "", nil
			}
			closeTo(0)
			return template.HTML(b.String()), nil
		}
		if kind == html.TextToken {
			if skip == "" {
				text := z.Text()
				visible = visible || strings.TrimSpace(string(text)) != ""
				template.HTMLEscape(&b, text)
			}
			continue
		}
		if kind != html.StartTagToken && kind != html.EndTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag, _ := z.TagName()
		name := string(tag)
		if skip != "" {
			if kind == html.EndTagToken && name == skip {
				skip = ""
			}
			continue
		}
		if kind == html.EndTagToken {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == name {
					closeTo(i)
					break
				}
			}
			continue
		}
		switch name {
		case "script", "style", "title", "iframe", "template", "noscript", "svg", "math", "object", "textarea":
			if kind == html.StartTagToken {
				skip = name
			}
		case "br", "hr":
			b.WriteString("<" + name + ">")
		case "h1", "h2", "h3", "h4", "h5", "h6", "section", "article", "div", "p", "b", "i", "strong", "em", "small", "code", "pre", "blockquote", "ul", "ol", "li", "dl", "dt", "dd", "table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "sup", "sub", "mark", "s", "del", "ins", "details", "summary":
			if len(stack) >= 128 {
				return "", domain.InvalidInput("report nesting limit exceeded")
			}
			b.WriteString("<" + name + ">")
			stack = append(stack, name)
		}
	}
	return "", domain.InvalidInput("report structure too complex")
}
