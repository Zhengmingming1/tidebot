package app

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/netproxy"
)

// Provider checks and model lists carry an API key. Go's default redirect handling
// forwards custom headers such as x-api-key to other hosts, and 307/308 also forward
// the request body. Only follow redirects within the configured origin.
func newProviderTestClient() *http.Client {
	c := netproxy.Client(20 * time.Second)
	c.CheckRedirect = providerCheckRedirect
	return c
}

func providerCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 {
		return errors.New("provider redirect refused")
	}
	initial := providerOrigin(via[0].URL)
	if req.URL.User != nil || providerOrigin(req.URL) != initial {
		return errors.New("provider redirect to another origin refused; set the Base URL to the final address")
	}
	return nil
}

func providerOrigin(u *url.URL) string {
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
