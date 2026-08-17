package browser

import (
	"os"
	"os/exec"
	"path/filepath"
)

// OpenAppWindow opens target in a borderless, chrome-less "app mode"
// window using whichever Chromium-based browser Find() locates: no tabs,
// no address bar, its own window. Uses its own dedicated profile — never
// the isolated session profile the scan itself drives — so this window's
// history/state stays separate from the logged-in Instagram session.
func OpenAppWindow(target string) error {
	exe, err := Find()
	if err != nil {
		return err
	}
	args := []string{
		"--app=" + target,
		"--user-data-dir=" + appProfileDir(),
		"--window-size=880,720",
		"--no-first-run",
		"--no-default-browser-check",
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func appProfileDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "instaframe", "app-window-profile")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}
