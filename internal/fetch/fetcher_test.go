package fetch

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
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
