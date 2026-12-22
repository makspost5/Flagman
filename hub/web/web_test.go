package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The hub's CSP forbids inline scripts, inline styles and external resources. A page that
// relies on them would break silently in the browser, so catch it here.
var forbidden = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`(?i)<script\b[^>]*>\s*[^<\s]`), "inline <script> code"},
	{regexp.MustCompile(`(?i)<style\b`), "<style> element"},
	{regexp.MustCompile(`(?i)\sstyle\s*=`), "style= attribute"},
	{regexp.MustCompile(`(?i)\son[a-z]+\s*=`), "on*= event handler"},
	{regexp.MustCompile(`(?i)javascript:`), "javascript: URL"},
	{regexp.MustCompile(`(?i)(?:src|href)\s*=\s*["']?(?:https?:)?//`), "external resource"},
}

var scriptTag = regexp.MustCompile(`(?i)<script\b[^>]*>`)

func TestNoInlineCodeOrExternalResources(t *testing.T) {
	static := Static()
	if _, err := fs.Stat(static, "index.html"); err != nil {
		t.Fatalf("index.html is not embedded: %v", err)
	}
	err := fs.WalkDir(static, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		body, err := fs.ReadFile(static, path)
		if err != nil {
			return err
		}
		for _, f := range forbidden {
			if loc := f.re.FindIndex(body); loc != nil {
				t.Errorf("%s: %s at byte %d", path, f.what, loc[0])
			}
		}
		for _, tag := range scriptTag.FindAll(body, -1) {
			if !strings.Contains(strings.ToLower(string(tag)), "src=") {
				t.Errorf("%s: <script> without src: %s", path, tag)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Scripts never turn text into markup: every element is built with createElement and text
// goes in as text nodes, so a title or a note with HTML in it stays text (issue #62). Nor do
// they run strings as code, or load anything from elsewhere.
var forbiddenInScripts = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`\b(?:inner|outer)HTML\b`), "innerHTML or outerHTML"},
	{regexp.MustCompile(`\b(?:set|parse)HTMLUnsafe\b`), "setHTMLUnsafe or parseHTMLUnsafe"},
	{regexp.MustCompile(`(?i)setAttribute(?:NS)?\s*\([^,]*["'` + "`" + `](?:on[a-z]*|href|src|style|xlink:href)["'` + "`" + `]`), "setAttribute of a handler, a URL or a style"},
	{regexp.MustCompile(`\binsertAdjacentHTML\b`), "insertAdjacentHTML"},
	{regexp.MustCompile(`\bcreateContextualFragment\b`), "createContextualFragment"},
	{regexp.MustCompile(`\bDOMParser\b`), "DOMParser"},
	{regexp.MustCompile(`\bdocument\.write(?:ln)?\b`), "document.write"},
	{regexp.MustCompile(`\bsrcdoc\b`), "srcdoc"},
	{regexp.MustCompile(`\beval\s*\(`), "eval"},
	{regexp.MustCompile(`\bnew\s+Function\b`), "new Function"},
	{regexp.MustCompile(`\bset(?:Timeout|Interval)\s*\(\s*["'` + "`" + `]`), "a timer with a string of code"},
	{regexp.MustCompile(`\.on[a-z]+\s*=`), "an on* handler property"},
	{regexp.MustCompile(`(?i)javascript:`), "javascript: URL"},
}

// publicLinks are the only pages elsewhere a script may link to, as whole quoted strings: the
// project's README and its guide to setting up a hub, from the banner of a snapshot page, which
// people without the hub open. They are links a person follows, never fetched.
var publicLinks = []string{
	"https://github.com/makspost5/Flagman#readme",
	"https://github.com/makspost5/Flagman/blob/main/docs/hub/install.md",
}

// The only absolute URL a script may hold: the SVG namespace, which is a name, not a fetch.
var externalURL = regexp.MustCompile(`(?:https?:)?//[a-zA-Z0-9.-]+\.[a-z]{2,}`)

func TestScriptsBuildNoMarkup(t *testing.T) {
	static := Static()
	found := 0
	err := fs.WalkDir(static, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".js") {
			return err
		}
		found++
		body, err := fs.ReadFile(static, path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(body), "\n") {
			code := line
			if strings.HasPrefix(strings.TrimSpace(code), "//") {
				continue // a comment line may name what the code must not use
			}
			for _, f := range forbiddenInScripts {
				if f.re.MatchString(code) {
					t.Errorf("%s:%d: %s: %s", path, i+1, f.what, strings.TrimSpace(line))
				}
			}
			for _, ok := range publicLinks {
				code = strings.ReplaceAll(code, `"`+ok+`"`, `""`)
			}
			for _, u := range externalURL.FindAllString(code, -1) {
				if u != "http://www.w3.org" {
					t.Errorf("%s:%d: external URL %s", path, i+1, u)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("no scripts embedded")
	}
}
