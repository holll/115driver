package driver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"
)

func TestProxyTransportIndependent(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		tr, err := ProxyTransport(scheme + "://a:b%40c@127.0.0.1:8080")
		if err != nil || tr == http.DefaultTransport {
			t.Fatal(err)
		}
		u, err := tr.Proxy(&http.Request{})
		if err != nil || u.Scheme != scheme || u.User.Username() != "a" {
			t.Fatal("missing proxy")
		}
	}
	tr, err := ProxyTransport("direct")
	if err != nil || tr.Proxy != nil {
		t.Fatal("not direct")
	}
	for _, raw := range []string{"abc", "http://u:secret%ZZ@localhost:8", "https://a:0", "socks4://localhost:1", "https://example.com/path"} {
		if _, err := ProxyTransport(raw); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid proxy accepted or leaked")
		}
	}
	c := New(WithProxy("invalid"))
	if _, err := c.Client.R().Get("https://offline.invalid/"); !errors.Is(err, errProxy) {
		t.Fatal(err)
	}
}
func TestProxyTransferAndProgress(t *testing.T) {
	var last int64
	tr := multipartRegressionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.Header.Get("Cookie") != "" {
			t.Errorf("insecure storage request")
		}
		if r.Body != nil {
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				return nil, err
			}
		}
		return multipartSuccessResponse(r), nil
	})
	c := newMultipartRegressionClient()
	c.SetHttpClient(&http.Client{Transport: tr, Timeout: time.Second})
	WithUpload(context.Background(), func(n int64) {
		if n <= last || n > 12 {
			t.Errorf("bad progress %d", n)
		}
		last = n
	})(c)
	dl := DownloadInfo{Url: FileDownloadUrl{Url: "https://offline.invalid/file"}, client: c.transferClient()}
	if dl.HTTPClient().Timeout <= time.Second {
		t.Fatal("metadata timeout inherited")
	}
	if _, err := dl.Get(); err != nil {
		t.Fatal(err)
	}
	oc, err := c.ossClient(OSSEndpoint, c.cachedOSSToken(), oss.EnableCRC(true), oss.EnableMD5(true))
	if err != nil {
		t.Fatal(err)
	}
	b, err := oc.Bucket("test-bucket")
	if err != nil {
		t.Fatal(err)
	}
	chunks := []oss.FileChunk{{Number: 1, Size: 6}, {Number: 2, Offset: 6, Size: 6}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = c.uploadMultipartParts(ctx, b, &UploadOSSParams{}, oss.InitiateMultipartUploadResult{Key: "file", UploadID: "upload"}, newMultipartTestFile(t, 12), chunks, 2, time.Hour, nil)
	if err != nil || last != 12 {
		t.Fatalf("progress %d: %v", last, err)
	}
}
