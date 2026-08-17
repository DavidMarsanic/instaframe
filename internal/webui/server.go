// Package webui serves a small local web page that drives a profile scan
// and lets the user pick which found photos to actually save. Deliberately
// a plain net/http server rather than a native GUI toolkit — those pull in
// cgo on at least one target platform, which the build pipeline doesn't
// support.
//
// Nothing found during a scan touches disk on its own: the picker only
// ever holds thumbnail URLs in the browser's own memory (streamed over
// SSE). A file is only ever written when the user explicitly downloads it
// — there's no local cache of someone else's content to clean up
// afterward, because one was never created.
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"sync"

	"instaframe/internal/browser"
	"instaframe/internal/feed"
	"instaframe/internal/session"
)

//go:embed index.html
var assets embed.FS

// Server holds the state of at most one in-progress scan at a time — this
// tool drives a single browser session, so there's never a reason to run
// two at once. browserCtx is kept around after a scan finishes so
// expanding a carousel can reuse the same already-logged-in tab instead of
// opening a second Chrome instance.
type Server struct {
	mu         sync.Mutex
	running    bool
	stop       chan struct{}
	events     chan sseEvent
	browserCtx context.Context
}

type sseEvent struct {
	Type    string     `json:"type"` // "post" | "status" | "error" | "done"
	Post    *feed.Post `json:"post,omitempty"`
	Message string     `json:"message,omitempty"`
}

func New() *Server {
	return &Server{}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/scan", s.handleScan)
	mux.HandleFunc("/api/stop", s.handleStop)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/download", s.handleDownload)
	mux.HandleFunc("/api/expand", s.handleExpand)
	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := assets.ReadFile("index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Username string `json:"username"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" {
		http.Error(w, "missing username", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		http.Error(w, "a scan is already running", http.StatusConflict)
		return
	}
	s.running = true
	s.stop = make(chan struct{})
	s.events = make(chan sseEvent, 64)
	stop := s.stop
	events := s.events
	s.mu.Unlock()

	go s.runScan(body.Username, stop, events)
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) runScan(username string, stop chan struct{}, events chan sseEvent) {
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		close(events)
	}()

	emit := func(e sseEvent) {
		select {
		case events <- e:
		case <-stop:
		}
	}

	chromePath, err := browser.Find()
	if err != nil {
		emit(sseEvent{Type: "error", Message: "No Chrome/Chromium-based browser found: " + err.Error()})
		return
	}

	ctx, _, err := session.NewBrowserContext(chromePath)
	if err != nil {
		emit(sseEvent{Type: "error", Message: "Couldn't open a browser window: " + err.Error()})
		return
	}
	s.mu.Lock()
	s.browserCtx = ctx
	s.mu.Unlock()

	stopCh := make(chan struct{})
	go func() {
		<-stop
		close(stopCh)
	}()

	scanner := feed.New(ctx, username,
		func(p feed.Post) { emit(sseEvent{Type: "post", Post: &p}) },
		func(msg string) { emit(sseEvent{Type: "status", Message: msg}) },
		stopCh,
	)

	if err := scanner.Run(); err != nil {
		emit(sseEvent{Type: "error", Message: err.Error()})
		return
	}
	emit(sseEvent{Type: "done"})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running && s.stop != nil {
		close(s.stop)
		s.stop = nil
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	events := s.events
	s.mu.Unlock()

	if events == nil {
		http.Error(w, "no scan running", http.StatusNotFound)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	for e := range events {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Username string   `json:"username"`
		URLs     []string `json:"urls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	saved, errs := downloadImages(body.Username, body.URLs)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"saved":  saved,
		"errors": errs,
	})
}

func (s *Server) handleExpand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL == "" {
		http.Error(w, "missing url", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	ctx := s.browserCtx
	s.mu.Unlock()
	if ctx == nil {
		http.Error(w, "no browser session yet — run a scan first", http.StatusConflict)
		return
	}

	posts, err := feed.ExpandCarousel(ctx, body.URL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"posts": posts})
}

// revealInFinder is used by the UI's "Show in Finder" action after a
// download completes — best-effort, platform-specific, never fatal if it
// fails.
func revealInFinder(path string) {
	_ = exec.Command("open", "-R", path).Start()
}
