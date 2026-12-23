// Package browser opens a page in the default browser of the person who runs the hub. Only
// the local hub does it (auth/local.go).
package browser

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// openWait is how long the hub waits for the system to say that it could not open the page.
const openWait = 5 * time.Second

// linkLife is longer than a sign-in link works (auth.LocalLinkTTL); a younger file may be
// the one that a browser is about to read.
const linkLife = 5 * time.Minute

// throughFile opens link by a page in dir that leads to it. The link must not get to other
// users of the machine, and on Linux they see each other's command lines; the file only its
// owner can read.
func throughFile(link, dir string, open func(path string) error) error {
	files, _ := os.ReadDir(dir)
	for _, e := range files {
		if ours, _ := filepath.Match("signin-*.html", e.Name()); !ours {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > linkLife {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	f, err := os.CreateTemp(dir, "signin-*.html") // mode 0600
	if err != nil {
		return err
	}
	l := html.EscapeString(link)
	_, err = f.WriteString(`<!DOCTYPE html><meta charset="utf-8"><title>Flagman</title>` +
		`<meta http-equiv="refresh" content="0;url=` + l + `"><a href="` + l + `">Sign in</a>` + "\n")
	if err = errors.Join(err, f.Close()); err == nil {
		err = open(f.Name())
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// appleScript is a script for osascript that opens link in the default browser. It goes to
// osascript on its input: command lines are open to other users on macOS too, and the open
// command with a file starts what opens .html files, which may be an editor.
func appleScript(link string) (string, error) {
	if strings.ContainsAny(link, "\"\\\r\n") {
		return "", errors.New("the link has a character that a script cannot carry")
	}
	return `open location "` + link + `"` + "\n", nil
}

// within runs f, which opens a page. One that has not ended in time did its work: xdg-open may
// live as long as the browser it started.
func within(wait time.Duration, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(wait):
		return nil
	}
}

// withDisplay adds the environment of the person's desktop to env when env has no display:
// systemd starts the hub at login before the desktop is there, and show prints what systemd
// learned since. xdg-open needs more of it than the display to find the browser.
func withDisplay(env []string, show func() string) ([]string, error) {
	if hasDisplay(env) {
		return env, nil
	}
	for _, line := range strings.Split(show(), "\n") {
		line = strings.TrimSpace(line)
		name, value, found := strings.Cut(line, "=")
		// systemctl quotes a value with special characters as $'...'; none of those matter here.
		if !found || strings.HasPrefix(value, "$'") || strings.HasPrefix(name, "FLAGMAN_HUB_") {
			continue
		}
		env = append(env, line)
	}
	if !hasDisplay(env) {
		return nil, errors.New("there is no desktop to open a browser on")
	}
	return env, nil
}

func hasDisplay(env []string) bool {
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		if value != "" && (name == "DISPLAY" || name == "WAYLAND_DISPLAY") {
			return true
		}
	}
	return false
}
