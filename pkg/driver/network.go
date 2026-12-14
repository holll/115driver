package driver

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var errProxy = errors.New("invalid 115 proxy: use direct or an HTTP, HTTPS, SOCKS5 or SOCKS5H URL")

// ProxyTransport returns a private transport. Empty means the environment's
// default, direct bypasses environment proxies, and a URL always uses that
// proxy. Never propagate parser errors: their text can include credentials.
func ProxyTransport(raw string) (*http.Transport, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errProxy
	}
	t := base.Clone()
	switch raw {
	case "":
		return t, nil
	case "direct":
		t.Proxy = nil
		return t, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, "?#\r\n\t ") || u.Path != "" && u.Path != "/" {
		return nil, errProxy
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errProxy
	}
	if u.Port() != "" {
		n, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || n == 0 {
			return nil, errProxy
		}
	}
	if u.User != nil {
		user := u.User.Username()
		pwd, _ := u.User.Password()
		if user == "" || strings.ContainsAny(user+pwd, "\x00\n\r") || strings.HasPrefix(u.Scheme, "socks") && (len(user) > 255 || len(pwd) > 255) {
			return nil, errProxy
		}
	}
	t.Proxy = http.ProxyURL(u)
	return t, nil
}

// SetProxy has no error return; a bad configuration must fail closed rather
// than let resty log the URL and send the next request without a proxy.
type invalidProxy struct{}

func (invalidProxy) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		r.Body.Close()
	}
	return nil, errProxy
}

// Transfer clients share connection pools and proxy policy with API requests,
// but never share the API cookie jar with storage hosts.
func (c *Pan115Client) transferClient() *http.Client {
	api := c.Client.GetClient()
	return &http.Client{Transport: api.Transport, CheckRedirect: api.CheckRedirect, Timeout: 24 * time.Hour}
}
