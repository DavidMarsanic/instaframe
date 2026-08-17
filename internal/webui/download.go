package webui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var unsafeChars = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// downloadDir returns (creating if needed) ~/Downloads/instaframe/<username>/
// — a clearly-named, easy-to-find subfolder rather than dropping files
// straight into Downloads itself.
func downloadDir(username string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Downloads", "instaframe", unsafeChars.ReplaceAllString(username, "_"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// downloadImages fetches each URL and saves it under the user's Downloads
// folder. Best-effort per file: one failure doesn't stop the rest.
func downloadImages(username string, urls []string) (saved []string, errs []string) {
	dir, err := downloadDir(username)
	if err != nil {
		return nil, []string{"couldn't create download folder: " + err.Error()}
	}

	client := &http.Client{Timeout: 20 * time.Second}

	for i, u := range urls {
		path, err := downloadOne(client, u, dir, i)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", u, err))
			continue
		}
		saved = append(saved, path)
	}
	if len(saved) > 0 {
		revealInFinder(saved[0])
	}
	return saved, errs
}

func downloadOne(client *http.Client, url, dir string, index int) (string, error) {
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	name := fmt.Sprintf("%03d_%d.jpg", index+1, time.Now().UnixNano()%100000)
	path := filepath.Join(dir, name)

	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	if _, err := io.Copy(f, resp.Body); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
