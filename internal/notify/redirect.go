package notify

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Notification requests carry private content, bearer tokens, and URLs with secrets
// (Telegram tokens, robot keys, signing parameters). Go adds the previous URL to
// redirected requests as Referer, and 307/308 forward the body. Only follow redirects
// within the configured origin.
var (
	errRedirectOrigin = errors.New("notification redirect to another origin refused; set the notification URL to the final address")
	errRedirectLimit  = errors.New("notification stopped after 10 redirects")
)

func notificationClient(base *http.Client) *http.Client {
	client := *base
	previous := base.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errRedirectLimit
		}
		if len(via) == 0 {
			return errRedirectOrigin
		}
		initial := via[0].URL
		if notificationOrigin(req.URL) != notificationOrigin(initial) {
			return errRedirectOrigin
		}
		// Relative redirects inherit the credentials of the configured URL.
		// Do not accept different credentials supplied by a redirect.
		if req.URL.User != nil {
			if initial.User == nil || req.URL.User.String() != initial.User.String() {
				return errRedirectOrigin
			}
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &client
}

func notificationOrigin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}
