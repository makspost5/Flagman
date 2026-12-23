//go:build !windows

package browser

import (
	"os"
	"os/exec"
	"runtime"
)

// Open opens link in the default browser, by a file in dir.
func Open(link, dir string) error {
	return throughFile(link, dir, func(path string) error {
		if runtime.GOOS == "darwin" {
			return run(openWait, nil, "/usr/bin/open", path)
		}
		env, err := withDisplay(os.Environ(), func() string {
			out, _ := exec.Command("systemctl", "--user", "show-environment").Output()
			return string(out)
		})
		if err != nil {
			return err
		}
		return run(openWait, env, "xdg-open", path)
	})
}
