// Package browser opens a page in the default browser of the person who runs the hub. Only
// the local hub does it (auth/local.go).
package browser

import (
	"errors"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// openWait is how long the hub waits for the system to say that it could not open the page.
const openWait = 5 * time.Second

// throughFile opens link by a page in dir that leads to it. The link signs in whoever has it
// first, and on macOS and Linux every user of the machine sees the command lines of the
// others; the file only its owner can read.
func throughFile(link, dir string, open func(path string) error) error {
	old, _ := filepath.Glob(filepath.Join(dir, "signin-*.html"))
	for _, p := range old {
		os.Remove(p)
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

// run runs a program that opens a page. One that has not ended within wait did its work:
// xdg-open may live as long as the browser it started. env nil is the hub's own.
func run(wait time.Duration, env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	return within(wait, cmd.Run)
}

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

// withDisplay adds to env where the person's desktop is when env does not say: systemd starts
// the hub at login before the desktop is there, and show prints what systemd learned since.
func withDisplay(env []string, show func() string) ([]string, error) {
	if hasDisplay(env) {
		return env, nil
	}
	for _, line := range strings.Split(show(), "\n") {
		switch name, _, _ := strings.Cut(line, "="); name {
		case "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP":
			env = append(env, strings.TrimSpace(line))
		}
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
