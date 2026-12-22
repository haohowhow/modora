package fetch

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestValidateURLAndBlockedIPs(t *testing.T) {
	if err := ValidateURL("https://modules.example.com/a.sgmodule"); err != nil {
		t.Fatalf("valid URL rejected: %v", err)
	}
	for _, raw := range []string{
		"http://modules.example.com/a.sgmodule",
		"https://user:pass@modules.example.com/a.sgmodule",
		"https://modules.example.com:8443/a.sgmodule",
		"https://127.0.0.1/a.sgmodule",
		"https://[::1]/a.sgmodule",
		"not a url",
	} {
		if err := ValidateURL(raw); err == nil {
			t.Errorf("ValidateURL(%q) unexpectedly succeeded", raw)
		}
	}
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "224.0.0.1", "198.18.0.1", "::1", "fc00::1", "fe80::1",
		"64:ff9b::169.254.169.254", "::127.0.0.1", "2002::1", "2001:db8::1",
	}
	for _, raw := range blocked {
		if !IsBlockedIP(net.ParseIP(raw)) {
			t.Errorf("IsBlockedIP(%s) = false, want true", raw)
		}
	}
	for _, raw := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if IsBlockedIP(net.ParseIP(raw)) {
			t.Errorf("IsBlockedIP(%s) = true, want false", raw)
		}
	}
}

func TestFetchConditional304AndErrors(t *testing.T) {
	c := NewClient()
	c.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("If-None-Match") == `"abc"` {
			return &http.Response{StatusCode: 304, Header: http.Header{"Etag": []string{`"abc"`}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if strings.Contains(req.URL.Host, "html") {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader("<html>"))}, nil
		}
		if strings.Contains(req.URL.Host, "big") {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(strings.Repeat("a", 64)))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}, "Etag": []string{`"new"`}}, Body: io.NopCloser(strings.NewReader("#!name=Ok\n"))}, nil
	})

	resp, err := c.Fetch(context.Background(), Request{URL: "https://ok.example.com/a.sgmodule", ETag: `"abc"`})
	if err != nil || !resp.NotModified {
		t.Fatalf("304 response = %+v err=%v", resp, err)
	}
	resp, err = c.Fetch(context.Background(), Request{URL: "https://ok.example.com/a.sgmodule"})
	if err != nil || resp.NotModified || string(resp.Body) != "#!name=Ok\n" || resp.ETag != `"new"` {
		t.Fatalf("200 response = %+v err=%v", resp, err)
	}

	c.MaxBytes = 8
	_, err = c.Fetch(context.Background(), Request{URL: "https://big.example.com/a"})
	var fe *Error
	if !AsError(err, &fe) || fe.Code != "RESPONSE_TOO_LARGE" {
		t.Fatalf("big error = %v", err)
	}
	_, err = c.Fetch(context.Background(), Request{URL: "https://html.example.com/a"})
	if !AsError(err, &fe) || fe.Code != "INVALID_CONTENT_TYPE" {
		t.Fatalf("html error = %v", err)
	}
	if _, err := c.Fetch(context.Background(), Request{URL: "http://example.com/a"}); err == nil {
		t.Fatal("expected http rejection")
	}
	var _ Fetcher = c
	_ = errors.New
}

func TestFetchSecurityAndEdgeCases(t *testing.T) {
	var fe *Error

	// Timeout returns UPSTREAM_TIMEOUT.
	timeoutClient := NewClient()
	timeoutClient.Timeout = 20 * time.Millisecond
	timeoutClient.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	if _, err := timeoutClient.Fetch(context.Background(), Request{URL: "https://slow.example.com/a"}); !AsError(err, &fe) || fe.Code != "UPSTREAM_TIMEOUT" {
		t.Fatalf("timeout err = %v, want UPSTREAM_TIMEOUT", err)
	}

	// Redirect to private IP is blocked.
	redirPriv := NewClient()
	redirPriv.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://127.0.0.1/secret"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	if _, err := redirPriv.Fetch(context.Background(), Request{URL: "https://pub.example.com/a"}); !AsError(err, &fe) || fe.Code != "SSRF_BLOCKED" {
		t.Fatalf("redirect to private IP err = %v, want SSRF_BLOCKED", err)
	}

	// Too many redirects.
	tooMany := NewClient()
	tooMany.MaxRedirects = 2
	tooMany.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://pub.example.com/loop"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	if _, err := tooMany.Fetch(context.Background(), Request{URL: "https://pub.example.com/start"}); !AsError(err, &fe) || fe.Code != "TOO_MANY_REDIRECTS" {
		t.Fatalf("too many redirects err = %v, want TOO_MANY_REDIRECTS", err)
	}

	// Cross-host redirect strips conditional and credential headers.
	var secondReq *http.Request
	redirHost := NewClient()
	redirHost.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "one.example.com" {
			req.Header.Set("Authorization", "Bearer secret")
			req.Header.Set("Cookie", "sid=123")
			req.Header.Set("Proxy-Authorization", "Basic abc")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://two.example.com/final"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}
		secondReq = req
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("#!name=Final\n")),
			Request:    req,
		}, nil
	})
	if _, err := redirHost.Fetch(context.Background(), Request{
		URL: "https://one.example.com/start", ETag: `"v1"`, LastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
	}); err != nil {
		t.Fatalf("cross-host redirect fetch failed: %v", err)
	}
	if secondReq == nil {
		t.Fatal("expected redirected request")
	}
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization", "If-None-Match", "If-Modified-Since"} {
		if v := secondReq.Header.Get(h); v != "" {
			t.Errorf("redirect leaked header %s=%q", h, v)
		}
	}

	// DNS resolving to private IP and mixed public+private are blocked.
	dnsClient := NewClient()
	dnsClient.lookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}, nil
	}
	if _, err := dnsClient.resolvePublicIPs(context.Background(), "priv.example.com"); !AsError(err, &fe) || fe.Code != "SSRF_BLOCKED" {
		t.Fatalf("private DNS err = %v, want SSRF_BLOCKED", err)
	}
	dnsClient.lookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}, {IP: net.ParseIP("192.168.1.1")}}, nil
	}
	if _, err := dnsClient.resolvePublicIPs(context.Background(), "mixed.example.com"); !AsError(err, &fe) || fe.Code != "SSRF_BLOCKED" {
		t.Fatalf("mixed DNS err = %v, want SSRF_BLOCKED", err)
	}
	dnsClient.lookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
	}
	if ips, err := dnsClient.resolvePublicIPs(context.Background(), "pub.example.com"); err != nil || len(ips) != 1 {
		t.Fatalf("public DNS = %v err=%v", ips, err)
	}

	// Content validation: HTML sniff with text/plain, invalid UTF-8, empty body, unexpected 304.
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode string
	}{
		{"html sniff", 200, "<!DOCTYPE html><html><body>err</body></html>", "INVALID_CONTENT_TYPE"},
		{"html tag sniff", 200, "\uFEFF  <html><body>err</body></html>", "INVALID_CONTENT_TYPE"},
		{"invalid utf8", 200, string([]byte{0xff, 0xfe, 0xfd}), "INVALID_ENCODING"},
		{"empty body", 200, "", "EMPTY_RESPONSE"},
		{"unexpected 304", 304, "", "UPSTREAM_HTTP_ERROR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient()
			c.transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			})
			_, err := c.Fetch(context.Background(), Request{URL: "https://check.example.com/a"})
			if !AsError(err, &fe) || fe.Code != tc.wantCode {
				t.Fatalf("%s err = %v, want %s", tc.name, err, tc.wantCode)
			}
		})
	}
}

type timeoutBodyReader struct {
	deadlineReached bool
}

func (r *timeoutBodyReader) Read(_ []byte) (int, error) {
	return 0, context.DeadlineExceeded
}
func (r *timeoutBodyReader) Close() error { return nil }

func TestFetchSanitizesURLErrorsAndClassifiesCancelAndBodyTimeout(t *testing.T) {
	var fe *Error

	// *url.Error must not leak secret path/token.
	secretURL := "https://secret.example.com/path/tok_super_secret?api_key=xyz"
	leakClient := NewClient()
	leakClient.transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: secretURL, Err: errors.New("dial tcp failed")}
	})
	_, err := leakClient.Fetch(context.Background(), Request{URL: secretURL})
	if err == nil || strings.Contains(err.Error(), "tok_super_secret") || strings.Contains(err.Error(), "api_key=xyz") {
		t.Fatalf("expected sanitized error without secrets, got %v", err)
	}

	// context.Canceled -> UPSTREAM_CANCELED.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelClient := NewClient()
	cancelClient.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})
	if _, err := cancelClient.Fetch(cancelCtx, Request{URL: "https://cancel.example.com/a"}); !AsError(err, &fe) || fe.Code != "UPSTREAM_CANCELED" {
		t.Fatalf("cancel err = %v, want UPSTREAM_CANCELED", err)
	}

	// Timeout during body read -> UPSTREAM_TIMEOUT.
	bodyTimeoutClient := NewClient()
	bodyTimeoutClient.transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       &timeoutBodyReader{},
		}, nil
	})
	if _, err := bodyTimeoutClient.Fetch(context.Background(), Request{URL: "https://bodytimeout.example.com/a"}); !AsError(err, &fe) || fe.Code != "UPSTREAM_TIMEOUT" {
		t.Fatalf("body timeout err = %v, want UPSTREAM_TIMEOUT", err)
	}
}
