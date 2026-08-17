package feed

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/chromedp/chromedp"
)

const carouselNavTimeout = 20 * time.Second

// expandScript finds the post's slide-track — the <ul> whose <li> children
// are the actual carousel slides — rather than scanning every <img> on the
// page. Confirmed against a real carousel post: this structure holds
// regardless of Instagram's current styling, since a swipeable carousel
// needs an ordered list either way, and list order is the true slide
// order (matters for numbering slides "1/5" etc. correctly). Skipping any
// <li> without an <img> (a video slide, or a non-content control) also
// means a carousel mixing photos and videos naturally keeps only the
// photos, the same filtering the grid does at a coarser level.
const expandScript = `(() => {
	const lists = Array.from(document.querySelectorAll('ul'))
		.map(ul => Array.from(ul.children).filter(li => li.tagName === 'LI'))
		.filter(items => items.length >= 2);
	if (lists.length === 0) return JSON.stringify([]);

	// The real slide-track is the candidate with the most items that
	// actually carry an <img> — picks the carousel over an unrelated <ul>
	// (nav, a suggestions strip) that happened to also have >=2 <li>s.
	let best = lists[0];
	let bestImgCount = -1;
	for (const items of lists) {
		const c = items.filter(li => li.querySelector('img')).length;
		if (c > bestImgCount) { bestImgCount = c; best = items; }
	}

	const slides = [];
	for (const li of best) {
		if (li.querySelector('video')) continue;
		const img = li.querySelector('img');
		if (!img) continue;
		const src = img.getAttribute('src') || '';
		if (!src) continue;
		slides.push({ src, alt: img.getAttribute('alt') || '' });
	}
	return JSON.stringify(slides);
})()`

var shortcodeFromURL = regexp.MustCompile(`/p/([^/]+)/`)

// ExpandCarousel navigates to a carousel post's permalink and returns each
// of its photo slides as its own Post, in true slide order (Index/Total
// set so the UI can show "2/5" etc). Best-effort: a post whose format
// this can't confidently parse (e.g. an interactive comparison slider
// rather than a plain multi-photo swipe) may return fewer slides than it
// actually has, or none — it never fabricates one it can't see.
func ExpandCarousel(ctx context.Context, postURL string) ([]Post, error) {
	navCtx, cancel := context.WithTimeout(ctx, carouselNavTimeout)
	err := chromedp.Run(navCtx, chromedp.Navigate(postURL))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("opening post: %w", err)
	}

	time.Sleep(3 * time.Second)

	if reason, err := checkBlocked(ctx); err == nil && reason != "" {
		return nil, fmt.Errorf("blocked while expanding carousel: %s", reason)
	}

	m := shortcodeFromURL.FindStringSubmatch(postURL)
	shortcode := ""
	if len(m) > 1 {
		shortcode = m[1]
	}

	var raw string
	evalCtx, cancel2 := context.WithTimeout(ctx, 10*time.Second)
	err = chromedp.Run(evalCtx, chromedp.Evaluate(expandScript, &raw))
	cancel2()
	if err != nil {
		return nil, fmt.Errorf("reading post content: %w", err)
	}

	imgs, err := decodeRawImgs(raw)
	if err != nil {
		return nil, fmt.Errorf("parsing post content: %w", err)
	}

	total := len(imgs)
	posts := make([]Post, 0, total)
	for i, img := range imgs {
		posts = append(posts, Post{
			Shortcode:    fmt.Sprintf("%s-%d", shortcode, i),
			URL:          postURL,
			ThumbURL:     img.Src,
			Alt:          img.Alt,
			SlideIndex:   i + 1,
			SlideTotal:   total,
		})
	}
	return posts, nil
}
