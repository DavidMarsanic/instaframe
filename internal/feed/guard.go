package feed

import (
	"context"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// blockSignals are substrings of page text or URL that indicate Instagram
// has interrupted the flow with a checkpoint, CAPTCHA, or rate-limit
// notice. These are engineering safety nets, not something to click
// through automatically: the right move is always to stop and let the
// human decide.
var blockSignals = []string{
	"checkpoint",
	"suspicious activity",
	"confirm your identity",
	"help us confirm",
	"please try again later",
	"try again later",
	"temporarily blocked",
	"we restrict certain activity",
	"unusual activity",
	"security check",
	"two-factor",
	"two factor",
	"enter the code",
	"enter the login code",
	"authentication code",
	"we sent a code",
	"action blocked",
}

// checkBlocked inspects the current URL and visible page text for signals
// that Instagram has stepped in (CAPTCHA, checkpoint, rate limiting). It
// returns a human-readable reason when blocked, or "" when clear.
func checkBlocked(ctx context.Context) (string, error) {
	var url, bodyText string
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	err := chromedp.Run(cctx,
		chromedp.Location(&url),
		chromedp.Evaluate(`document.body ? document.body.innerText.slice(0, 2000) : ""`, &bodyText),
	)
	if err != nil {
		// If we can't even inspect the page, don't fail the whole run over
		// it — treat as "not blocked" and let the caller's own error
		// handling surface any real problem.
		return "", nil
	}

	lowerURL := strings.ToLower(url)
	lowerBody := strings.ToLower(bodyText)

	if strings.Contains(lowerURL, "/challenge/") || strings.Contains(lowerURL, "/accounts/suspended") {
		return "Instagram has redirected to a checkpoint/verification page", nil
	}
	if strings.Contains(lowerURL, "two_factor") {
		return "Instagram is asking for a two-factor authentication code", nil
	}

	for _, signal := range blockSignals {
		if strings.Contains(lowerBody, signal) {
			return "Instagram page contains a block/verification signal: \"" + signal + "\"", nil
		}
	}

	return "", nil
}

// isLoggedOut checks both the URL and the page's own DOM for signs we're
// not authenticated. Instagram renders a login form client-side rather
// than always redirecting to a /login-style URL, so the DOM check matters
// just as much as the URL one.
func isLoggedOut(ctx context.Context) bool {
	var url, hasPasswordField string
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	err := chromedp.Run(cctx,
		chromedp.Location(&url),
		chromedp.Evaluate(`document.querySelector('input[type="password"], input[name="password"]') ? "yes" : "no"`, &hasPasswordField),
	)
	if err != nil {
		return false
	}

	lower := strings.ToLower(url)
	if strings.Contains(lower, "/accounts/login") {
		return true
	}
	return hasPasswordField == "yes"
}
