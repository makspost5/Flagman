package browser

import "golang.org/x/sys/windows"

// Open opens link in the default browser. Windows shows a command line only to the same user
// and the administrators, so no file is needed; dir is not used.
func Open(link, _ string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	return within(openWait, func() error {
		return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
	})
}
