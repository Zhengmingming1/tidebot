package official

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// IM requests put robot keys and access tokens in their URLs. Keep redirects on the
// declared origin without changing the shared client used by RSS and web monitoring.
func imClient() *http.Client {
	client := *httpClient
	previous := httpClient.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) == 0 || imOrigin(req.URL) != imOrigin(via[0].URL) || req.URL.User != nil {
			return errors.New("IM redirect to another origin refused")
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &client
}

func imOrigin(u *url.URL) string {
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
