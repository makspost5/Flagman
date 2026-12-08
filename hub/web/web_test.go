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
