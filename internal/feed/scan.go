// Package feed drives the actual Instagram profile scan: navigate to a
// profile, scroll it into view a bit at a time (paced, not all at once),
// and classify each grid tile as a plain photo or something to skip
// (video, reel, or a carousel whose cover isn't a plain photo).
package feed

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/chromedp/chromedp"
)

// Post is one photo — either a grid tile directly, or one slide pulled out
// of a carousel (gallery) post via ExpandCarousel.
type Post struct {
	Shortcode  string `json:"shortcode"`
	URL        string `json:"url"`        // instagram.com permalink
	ThumbURL   string `json:"thumbUrl"`   // CDN image, used for both the picker and the actual download
	Alt        string `json:"alt"`        // Instagram's own accessible description — doubles as hover metadata (grid tiles: auto-generated "Photo by X on <date>..."; carousel slides: the post's actual caption)
	IsCarousel bool   `json:"isCarousel"` // true for a carousel cover tile — ExpandCarousel pulls its other slides
	SlideIndex int    `json:"slideIndex,omitempty"` // 1-based position within its carousel, e.g. 2 of "2/5" — 0 for a plain (non-carousel) post
	SlideTotal int    `json:"slideTotal,omitempty"` // total slide count for the same carousel, e.g. 5 of "2/5"
}

const (
	loginWaitTimeout = 10 * time.Minute
	loginPollEvery   = 2 * time.Second

	navTimeout = 20 * time.Second

	// Deliberately generous and randomized, matching the same reasoning
	// fberadicator uses for its own between-batch pauses: a tight,
	// consistent cadence is itself a signal Instagram's abuse detection
	// watches for, and this tool is explicitly meant to display images a
	// few at a time rather than hammering the profile for everything at
	// once.
	scrollMinMs = 2500
	scrollMaxMs = 6000

	maxStalls = 3
)

// Scanner drives one profile's scan against an already-open chromedp
// browser context, reporting newly-found photo posts as it goes so a
// caller (the web UI) can display them incrementally rather than waiting
// for the whole profile to finish.
type Scanner struct {
	ctx      context.Context
	username string
	onPost   func(Post)
	onStatus func(string)
	stop     <-chan struct{}
}

func New(ctx context.Context, username string, onPost func(Post), onStatus func(string), stop <-chan struct{}) *Scanner {
	return &Scanner{ctx: ctx, username: username, onPost: onPost, onStatus: onStatus, stop: stop}
}

func (s *Scanner) status(format string, args ...any) {
	if s.onStatus != nil {
		s.onStatus(fmt.Sprintf(format, args...))
	}
}

// Run navigates to the profile and scrolls/classifies until every loaded
// post has been seen, the stop channel closes, or Instagram signals a
// block that needs a human.
func (s *Scanner) Run() error {
	url := fmt.Sprintf("https://www.instagram.com/%s/", s.username)
	if err := s.navigate(url); err != nil {
		return fmt.Errorf("opening profile: %w", err)
	}

	if err := s.ensureReady(); err != nil {
		return err
	}

	seen := map[string]bool{}
	stalls := 0
	lastCount := -1

	for {
		select {
		case <-s.stop:
			s.status("Stopped.")
			return nil
		default:
		}

		posts, err := s.collectVisiblePosts()
		if err != nil {
			return fmt.Errorf("reading grid: %w", err)
		}
		newCount := 0
		for _, p := range posts {
			if seen[p.Shortcode] {
				continue
			}
			seen[p.Shortcode] = true
			newCount++
			if s.onPost != nil {
				s.onPost(p)
			}
		}
		if newCount > 0 {
			s.status("Found %d more image post(s) — %d total so far.", newCount, len(seen))
		}

		if reason, err := checkBlocked(s.ctx); err == nil && reason != "" {
			s.status("Paused — Instagram is showing a security check (%s). Resolve it in the window, then this will continue automatically.", reason)
			if err := s.waitPastBlock(); err != nil {
				return err
			}
			continue
		}

		if len(seen) == lastCount {
			stalls++
			if stalls >= maxStalls {
				s.status("Reached the end of %s's posts — %d image post(s) found.", s.username, len(seen))
				return nil
			}
		} else {
			stalls = 0
		}
		lastCount = len(seen)

		if err := s.scrollOnePage(); err != nil {
			return fmt.Errorf("scrolling: %w", err)
		}
		s.pace()
	}
}

func (s *Scanner) navigate(url string) error {
	ctx, cancel := context.WithTimeout(s.ctx, navTimeout)
	defer cancel()
	return chromedp.Run(ctx, chromedp.Navigate(url))
}

// ensureReady waits past a login prompt or block if either is showing when
// the scan starts, the same patient-polling shape fberadicator uses: a
// fresh navigation can land on an in-flight redirect or cookie-consent
// dialog that looks indistinguishable from "logged out" for a moment.
func (s *Scanner) ensureReady() error {
	deadline := time.Now().Add(loginWaitTimeout)
	alerted := false
	for time.Now().Before(deadline) {
		if !isLoggedOut(s.ctx) {
			if reason, err := checkBlocked(s.ctx); err == nil && reason == "" {
				return nil
			}
		}
		if !alerted {
			s.status("Please finish logging into Instagram (and dismiss any cookie prompt) in the window that just opened. This will continue automatically once you're through.")
			alerted = true
		}
		select {
		case <-s.stop:
			return fmt.Errorf("stopped while waiting to log in")
		case <-time.After(loginPollEvery):
		}
	}
	return fmt.Errorf("timed out waiting for login")
}

func (s *Scanner) waitPastBlock() error {
	for {
		select {
		case <-s.stop:
			return fmt.Errorf("stopped")
		case <-time.After(loginPollEvery):
		}
		if reason, err := checkBlocked(s.ctx); err == nil && reason == "" {
			s.status("Looks clear now — continuing.")
			return nil
		}
	}
}

// collectPostsScript finds every grid tile linking to a plain post
// permalink (/p/<shortcode>/) and reads its thumbnail. Reels and videos
// live under a distinct /reel/<shortcode>/ permalink instead, so matching
// on /p/ alone already excludes them — confirmed against a real profile's
// grid, including several Reels (each tagged with a "Clip" icon, none of
// them ever under a /p/ URL). A cover tagged "Carousel" is still a
// photo-led album and kept.
//
// This used to instead select on img[alt^="Photo "] — Instagram's
// auto-generated accessible description ("Photo by X on <date>...") shown
// to logged-out viewers. That description simply doesn't exist for a
// logged-in session: there, alt is the post's own caption text instead,
// so the old selector silently matched nothing. Permalink shape is the
// stable signal across both.
const collectPostsScript = `(() => {
	const anchors = Array.from(document.querySelectorAll('a[href*="/p/"]'));
	const out = [];
	for (const a of anchors) {
		const href = a.getAttribute('href') || '';
		const m = href.match(/\/p\/([^\/]+)\//);
		if (!m) continue;
		const img = a.querySelector('img');
		if (!img) continue;
		const svgLabels = Array.from(a.querySelectorAll('svg')).map(s => s.getAttribute('aria-label'));
		out.push({
			shortcode: m[1],
			url: 'https://www.instagram.com' + href,
			thumbUrl: img.getAttribute('src') || '',
			alt: img.getAttribute('alt') || '',
			isCarousel: svgLabels.includes('Carousel'),
		});
	}
	return JSON.stringify(out);
})()`

func (s *Scanner) collectVisiblePosts() ([]Post, error) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()

	var raw string
	if err := chromedp.Run(ctx, chromedp.Evaluate(collectPostsScript, &raw)); err != nil {
		return nil, err
	}
	return decodePosts(raw)
}

// scrollOnePage advances the profile's inner grid container (not the
// window — Instagram's grid lives in its own scrollable element, and
// scrolling the window risks landing on/activating an unrelated element,
// confirmed while developing this against a real profile) by roughly one
// screen height, which is enough to trigger Instagram's own lazy-loading
// without jumping so far that intermediate posts get skipped.
const scrollScript = `(() => {
	const candidates = Array.from(document.querySelectorAll('*'))
		.filter(el => el.scrollHeight > el.clientHeight + 200);
	let scrolled = false;
	for (const el of candidates) {
		el.scrollTop += Math.round(el.clientHeight * 0.8);
		scrolled = true;
	}
	if (!scrolled) window.scrollBy(0, Math.round(window.innerHeight * 0.8));
})()`

func (s *Scanner) scrollOnePage() error {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	return chromedp.Run(ctx, chromedp.Evaluate(scrollScript, nil))
}

// pace pauses for a randomized interval before the next scroll — see the
// scrollMinMs/scrollMaxMs doc comment for why this is randomized rather
// than fixed.
func (s *Scanner) pace() {
	d := time.Duration(scrollMinMs+rand.Intn(scrollMaxMs-scrollMinMs)) * time.Millisecond
	select {
	case <-s.stop:
	case <-time.After(d):
	}
}
