package local

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// What a redirect may be reported as when it is not a plain path of the app's.
const (
	anotherServer = "another server"
	unshownPath   = "another address of the app"
	noAddress     = "no address"
)

// plainPath is a path that is safe to show in a terminal and to an agent.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9._~%:/-]{0,199}$`)

// redirectsTo is where a 3xx leads, in words that may be reported, and empty for
// any other answer. The application wrote the address, and a login puts tokens in
// it, so only the path is kept, and only at the application's own address.
func redirectsTo(resp *http.Response) string {
	if resp.StatusCode/100 != 3 {
		return ""
	}
	to, err := resp.Location()
	if err != nil {
		return noAddress
	}
	if !airgap.SameOrigin(to, resp.Request.URL) {
		return anotherServer
	}
	path, _, _ := strings.Cut(urlshape.Reduce(to.String()), "?")
	if !plainPath.MatchString(path) {
		return unshownPath
	}
	return path
}

// RedirectWords says what a redirect was, who does not follow it, and which
// setting to change. asked is the path that was called and key the setting that
// holds it. It is empty when to is.
func RedirectWords(to, asked, key, sender string) string {
	if to == "" {
		return ""
	}
	words := ", a redirect to " + to + ". " + sender
	if !strings.HasPrefix(to, "/") || strings.Contains(to, urlshape.TokenSegment) || to == asked {
		return words
	}
	if strings.TrimRight(to, "/") == strings.TrimRight(asked, "/") {
		return words + ". Set " + key + " to " + to
	}
	return words + ". If that is the right address, set " + key + " to " + to
}

// WebhookRedirect is RedirectWords for a webhook.
func WebhookRedirect(to, asked string) string {
	return RedirectWords(to, asked, "webhook_path",
		"Stripe counts a redirect as a failed delivery, and other senders differ")
}
