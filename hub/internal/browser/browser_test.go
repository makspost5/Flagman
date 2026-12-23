package browser

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const link = `http://127.0.0.1:8780/auth/local?code=abc&x="><script>alert(1)</script>`

// A command line is open to the other users of a Mac or a Linux machine; the file is not.
func TestOpenThroughAFile(t *testing.T) {
	dir := t.TempDir()
	var opened string
	if err := throughFile(link, dir, func(path string) error { opened = path; return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(opened, "code=") || filepath.Dir(opened) != dir {
		t.Fatalf("opened %q", opened)
	}
	b, err := os.ReadFile(opened)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "<script>alert") || !strings.Contains(string(b), html.EscapeString(link)) {
		t.Fatalf("page: %s", b)
	}
	if fi, _ := os.Stat(opened); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestOldFilesGo(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "hub.db")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var first, second string
	_ = throughFile(link, dir, func(path string) error { first = path; return nil })
	_ = throughFile(link, dir, func(path string) error { second = path; return nil })
	if first == second {
		t.Fatal("the same name twice: a browser may show the old page")
	}
	if _, err := os.Stat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the used file stays: %v", err)
	}
	for _, p := range []string{second, keep} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAFailedOpenLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	if err := throughFile(link, dir, func(string) error { return errors.New("no display") }); err == nil {
		t.Fatal("no error")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("left: %v", left)
	}
}

// TestMain lets the test binary play the opener program.
func TestMain(m *testing.M) {
	switch os.Getenv("FLAGMAN_TEST_OPENER") {
	case "ok":
		os.Exit(0)
	case "fail":
		os.Exit(3)
	case "hang":
		time.Sleep(20 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRunOpener(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		mode string
		wait time.Duration
		ok   bool
	}{
		{"ok", 15 * time.Second, true},
		{"fail", 15 * time.Second, false},
		{"hang", 300 * time.Millisecond, true}, // xdg-open may live as long as the browser
	} {
		t.Setenv("FLAGMAN_TEST_OPENER", c.mode)
		start := time.Now()
		if err := run(c.wait, nil, self, "page.html"); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.mode, err)
		}
		if d := time.Since(start); c.mode == "hang" && d > 10*time.Second {
			t.Errorf("waited %v for a program that does not end", d)
		}
	}
	if err := run(15*time.Second, nil, filepath.Join(t.TempDir(), "no-such-program")); err == nil {
		t.Error("a missing program is not an error")
	}
}

// systemd starts the hub before the desktop is there, so its own environment has no display;
// the desktop tells the user's systemd about it later.
func TestDisplay(t *testing.T) {
	desktop := "HOME=/home/x\nDISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\nXAUTHORITY=/run/user/1000/auth\n"
	asked := 0
	show := func(answer string) func() string { return func() string { asked++; return answer } }

	env, err := withDisplay([]string{"HOME=/home/x", "DISPLAY=:1"}, show(desktop))
	if err != nil || asked != 0 || strings.Join(env, " ") != "HOME=/home/x DISPLAY=:1" {
		t.Fatalf("a display of its own: %v %v, asked %d", env, err, asked)
	}
	env, err = withDisplay([]string{"HOME=/home/x", "DISPLAY="}, show(desktop))
	if got := strings.Join(env, " "); err != nil ||
		got != "HOME=/home/x DISPLAY= DISPLAY=:0 WAYLAND_DISPLAY=wayland-0 XAUTHORITY=/run/user/1000/auth" {
		t.Fatalf("from systemd: %q %v", got, err)
	}
	if _, err = withDisplay([]string{"HOME=/home/x"}, show("HOME=/home/x\n")); err == nil {
		t.Fatal("no display anywhere is not an error: a text browser would get the link")
	}
}
