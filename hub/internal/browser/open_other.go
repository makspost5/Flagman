//go:build !windows

package browser

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Open opens link in the default browser. On Linux it goes there by a file in dir.
func Open(link, dir string) error {
	if runtime.GOOS == "darwin" {
		script, err := appleScript(link)
		if err != nil {
			return err
		}
		cmd := exec.Command("/usr/bin/osascript")
		cmd.Stdin = strings.NewReader(script)
		return within(openWait, cmd.Run)
	}
	return throughFile(link, dir, func(path string) error {
		env, err := withDisplay(os.Environ(), userEnvironment)
		if err != nil {
			return err
		}
		cmd := exec.Command("xdg-open", path)
		cmd.Env = env
		return within(openWait, cmd.Run)
	})
}

// userEnvironment is what the user's systemd knows of the desktop; "" when it does not answer.
func userEnvironment() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
	return string(out)
}
