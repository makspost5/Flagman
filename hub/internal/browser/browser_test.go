package browser

import (
	"errors"
	"html"
	"os"
	"os/exec"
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
	dir := filepath.Join(t.TempDir(), "a [b] c") // not a pattern
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "hub.db")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var files []string
	open := func(path string) error { files = append(files, path); return nil }
	for range 2 {
		if err := throughFile(link, dir, open); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-time.Hour)
	if err := errors.Join(os.Chtimes(files[0], long, long), os.Chtimes(keep, long, long)); err != nil {
		t.Fatal(err)
	}
	if err := throughFile(link, dir, open); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(files[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the used file stays: %v", err)
	}
	for _, p := range []string{files[1], files[2], keep} { // a browser may still be reading files[1]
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
	}
	os.Exit(m.Run())
}

func TestRunOpener(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for mode, ok := range map[string]bool{"ok": true, "fail": false} {
		t.Setenv("FLAGMAN_TEST_OPENER", mode)
		if err := within(time.Minute, exec.Command(self, "page.html").Run); (err == nil) != ok {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

// xdg-open may live as long as the browser it started.
func TestWithinDoesNotWaitForever(t *testing.T) {
	end := make(chan struct{})
	defer close(end)
	if err := within(10*time.Millisecond, func() error { <-end; return errors.New("late") }); err != nil {
		t.Fatal(err)
	}
}

func TestAppleScript(t *testing.T) {
	got, err := appleScript("http://127.0.0.1:8780/auth/local?code=a-b_c")
	if err != nil || got != `open location "http://127.0.0.1:8780/auth/local?code=a-b_c"`+"\n" {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{`http://x/" & (do shell script "id") & "`, `http://x/\`, "http://x/\nbeep"} {
		if s, err := appleScript(bad); err == nil {
			t.Errorf("%q became %q", bad, s)
		}
	}
}

// systemd starts the hub before the desktop is there, so its own environment has no display;
// the desktop tells the user's systemd about it later.
func TestDisplay(t *testing.T) {
	desktop := "HOME=/home/x\nDISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\nXAUTHORITY=/run/user/1000/auth\n" +
		"KDE_SESSION_VERSION=6\nXDG_DATA_DIRS=/usr/share:/var/lib/snapd/desktop\nFLAGMAN_HUB_ADDR=x\nODD=$'a\\nb'\n\n"
	asked := 0
	show := func(answer string) func() string { return func() string { asked++; return answer } }

	env, err := withDisplay([]string{"HOME=/home/x", "DISPLAY=:1"}, show(desktop))
	if err != nil || asked != 0 || strings.Join(env, " ") != "HOME=/home/x DISPLAY=:1" {
		t.Fatalf("a display of its own: %v %v, asked %d", env, err, asked)
	}
	env, err = withDisplay([]string{"HOME=/home/x", "DISPLAY="}, show(desktop))
	if got := strings.Join(env, " "); err != nil ||
		got != "HOME=/home/x DISPLAY= HOME=/home/x DISPLAY=:0 WAYLAND_DISPLAY=wayland-0 XAUTHORITY=/run/user/1000/auth "+
			"KDE_SESSION_VERSION=6 XDG_DATA_DIRS=/usr/share:/var/lib/snapd/desktop" {
		t.Fatalf("from systemd: %q %v", got, err)
	}
	if _, err = withDisplay([]string{"HOME=/home/x"}, show("HOME=/home/x\n")); err == nil {
		t.Fatal("no display anywhere is not an error: a text browser would get the link")
	}
}
