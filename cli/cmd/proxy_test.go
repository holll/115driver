package cmd

import (
	"net/http"
	"strings"
	"testing"
)

func TestCLIProxy(t *testing.T) {
	t.Setenv("DRIVER115_PROXY", "http://user:secret%XX@localhost:8")
	if _, err := configuredClient(false); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("invalid proxy accepted or leaked")
	}
	t.Setenv("DRIVER115_PROXY", "socks5://127.0.0.1:1080")
	c, err := configuredClient(false)
	if err != nil {
		t.Fatal(err)
	}
	tr := c.Client.GetClient().Transport.(*http.Transport)
	u, err := tr.Proxy(nil)
	if err != nil || u.Scheme != "socks5" || u.Port() != "1080" {
		t.Fatal("missing CLI proxy")
	}
}
