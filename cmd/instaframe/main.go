// Command instaframe scans a public Instagram profile for image posts —
// skipping videos and reels — and lets you pick which ones to save. Bare
// invocation opens a local browser UI.
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"instaframe/internal/browser"
	"instaframe/internal/webui"
)

func main() {
	os.Exit(run())
}

func run() int {
	widenPATH()

	srv := webui.New()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: starting local server:", err)
		return 1
	}
	addr := "http://" + ln.Addr().String()

	httpSrv := &http.Server{Handler: srv.Handler()}
	go func() {
		_ = httpSrv.Serve(ln)
	}()

	target := addr + "/"
	fmt.Fprintln(os.Stderr, "Instaframe running at", addr, "— press Ctrl+C to quit")

	// When a host process (securexe-launcher) is the one showing the UI —
	// in its own native window, so it can get a real Dock identity instead
	// of a spawned Chrome window — it sets this before starting us and
	// watches this same stderr line to discover the URL. Opening our own
	// Chrome window too would just leave a second, redundant one.
	if os.Getenv("SECUREXE_HOSTED") == "" {
		if err := browser.OpenAppWindow(target); err != nil {
			fmt.Fprintln(os.Stderr, "couldn't open a window automatically:", err)
			fmt.Fprintln(os.Stderr, "open this URL manually:", target)
		}
	}

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	<-ch
	return 0
}

// widenPATH adds common tool-install directories a GUI-launched process
// often lacks — see video-clipper's identical helper for the full
// reasoning (macOS gives a Finder/Securexe-launched process a bare PATH
// that skips Homebrew's install location entirely).
func widenPATH() {
	home, _ := os.UserHomeDir()
	candidates := []string{
		"/opt/homebrew/bin", "/opt/homebrew/sbin",
		"/usr/local/bin", "/usr/local/sbin",
		home + "/.local/bin",
	}
	current := os.Getenv("PATH")
	existing := map[string]bool{}
	for _, p := range filepath.SplitList(current) {
		existing[p] = true
	}
	var toAdd []string
	for _, dir := range candidates {
		if dir == "" || existing[dir] {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			toAdd = append(toAdd, dir)
		}
	}
	if len(toAdd) == 0 {
		return
	}
	toAdd = append(toAdd, current)
	os.Setenv("PATH", strings.Join(toAdd, string(os.PathListSeparator)))
}
