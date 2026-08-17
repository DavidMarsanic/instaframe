// Command probe is a throwaway diagnostic for inspecting a carousel post's
// slide-list structure and ordering. Not part of the shipped tool.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/chromedp/chromedp"

	"instaframe/internal/browser"
	"instaframe/internal/session"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: probe <instagram-post-url>")
		os.Exit(1)
	}
	postURL := os.Args[1]

	chromePath, err := browser.Find()
	if err != nil {
		fmt.Println("chrome not found:", err)
		os.Exit(1)
	}

	ctx, _, err := session.NewBrowserContext(chromePath)
	if err != nil {
		fmt.Println("browser context:", err)
		os.Exit(1)
	}

	navCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := chromedp.Run(navCtx, chromedp.Navigate(postURL)); err != nil {
		fmt.Println("navigate:", err)
		os.Exit(1)
	}

	time.Sleep(6 * time.Second)

	// Look specifically for the carousel's own slide-track: a <ul> whose
	// <li> children each hold exactly one content image — the structure a
	// swipeable carousel needs regardless of Instagram's current styling —
	// rather than every <img> on the whole page.
	const probe = `(() => {
		const lists = Array.from(document.querySelectorAll('ul'));
		const candidates = lists
			.map(ul => ({
				ul,
				items: Array.from(ul.children).filter(li => li.tagName === 'LI'),
			}))
			.filter(c => c.items.length >= 2)
			.map(c => ({
				itemCount: c.items.length,
				slides: c.items.map((li, i) => {
					const img = li.querySelector('img');
					const video = li.querySelector('video');
					return {
						index: i,
						hasImg: !!img,
						hasVideo: !!video,
						alt: img ? (img.getAttribute('alt') || '').slice(0, 60) : null,
						src: img ? (img.getAttribute('src') || '').slice(0, 70) : null,
					};
				}),
			}));
		return JSON.stringify(candidates, null, 2);
	})()`

	var result string
	for attempt := 1; attempt <= 5; attempt++ {
		evalCtx, cancel2 := context.WithTimeout(ctx, 10*time.Second)
		err := chromedp.Run(evalCtx, chromedp.Evaluate(probe, &result))
		cancel2()
		if err == nil {
			break
		}
		fmt.Println("attempt", attempt, "failed:", err)
		time.Sleep(2 * time.Second)
	}
	fmt.Println(result)
}
