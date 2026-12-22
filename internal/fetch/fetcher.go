// Package fetch implements SSRF-protected HTTPS module fetching, conditional
// caching (ETag/Last-Modified), size limits, and bounded concurrency.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultTimeout      = 30 * time.Second
	DefaultMaxBytes     = 2 * 1024 * 1024 // 2 MiB after decompression
	DefaultMaxRedirects = 5
	DefaultConcurrency  = 5
)

// Error is a structured fetch error with a stable code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Request describes a conditional fetch for an upstream module source.
type Request struct {
	URL          string
	ETag         string
	LastModified string
}

// Response carries validated upstream bytes and cache validators.
type Response struct {
	NotModified  bool
	Body         []byte
	ETag         string
	LastModified string
	StatusCode   int
}

// Fetcher downloads remote Surge modules under strict SSRF and size guards.
type Fetcher interface {
	Fetch(ctx context.Context, req Request) (Response, error)
}

// Client implements Fetcher with SSRF protections.
type Client struct {
	Timeout      time.Duration
	MaxBytes     int64
	MaxRedirects int

	// transport and lookupIP are only injectable by tests in this package.
	transport     http.RoundTripper
	lookupIP      func(ctx context.Context, host string) ([]net.IPAddr, error)
	transportOnce sync.Once
	defaultRT     http.RoundTripper
}

// NewClient constructs a Client with safe defaults per Section 7 of DEVELOPMENT.md.
func NewClient() *Client {
	return &Client{
		Timeout:      DefaultTimeout,
		MaxBytes:     DefaultMaxBytes,
		MaxRedirects: DefaultMaxRedirects,
	}
}

// Fetch downloads a module over HTTPS after validating URL, redirects, DNS
// resolution, response status, content type, size, and UTF-8 encoding.
func (c *Client) Fetch(ctx context.Context, req Request) (Response, error) {
	if err := ValidateURL(req.URL); err != nil {
		return Response{}, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	maxBytes := c.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	maxRedirects := c.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}

	httpReq, err := http.NewRequestWithContext(runCtx, http.MethodGet, req.URL, nil)
	if err != nil {
		return Response{}, &Error{Code: "INVALID_URL", Message: err.Error()}
	}
	httpReq.Header.Set("User-Agent", "Modora/0.1")
	httpReq.Header.Set("Accept", "text/plain, */*;q=0.1")
	if req.ETag != "" {
		httpReq.Header.Set("If-None-Match", req.ETag)
	}
	if req.LastModified != "" {
		httpReq.Header.Set("If-Modified-Since", req.LastModified)
	}

	client := &http.Client{
		Timeout:   timeout,
		Transport: c.buildTransport(),
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return &Error{Code: "TOO_MANY_REDIRECTS", Message: "too many redirects"}
			}
			if err := ValidateURL(next.URL.String()); err != nil {
				return err
			}
			next.Header.Del("Authorization")
			next.Header.Del("Cookie")
			next.Header.Del("Proxy-Authorization")
			if len(via) > 0 && !strings.EqualFold(next.URL.Host, via[len(via)-1].URL.Host) {
				next.Header.Del("If-None-Match")
				next.Header.Del("If-Modified-Since")
			}
			return nil
		},
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		var fetchErr *Error
		if AsError(err, &fetchErr) {
			return Response{}, fetchErr
		}
		if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
			return Response{}, &Error{Code: "UPSTREAM_CANCELED", Message: "upstream request canceled"}
		}
		if runCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			return Response{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: sanitizeRequestError(err)}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return Response{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: sanitizeRequestError(err)}
		}
		return Response{}, &Error{Code: "UPSTREAM_UNAVAILABLE", Message: sanitizeRequestError(err)}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		if req.ETag == "" && req.LastModified == "" {
			return Response{}, &Error{Code: "UPSTREAM_HTTP_ERROR", Message: "unexpected HTTP 304 without conditional request headers"}
		}
		return Response{
			NotModified:  true,
			StatusCode:   resp.StatusCode,
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Response{}, &Error{Code: "UPSTREAM_HTTP_ERROR", Message: fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)}
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		return Response{}, &Error{Code: "INVALID_CONTENT_TYPE", Message: "upstream returned an HTML page"}
	}

	limited := io.LimitReader(resp.Body, maxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
			return Response{}, &Error{Code: "UPSTREAM_CANCELED", Message: "upstream request canceled"}
		}
		if runCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			return Response{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: sanitizeRequestError(err)}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return Response{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: sanitizeRequestError(err)}
		}
		return Response{}, &Error{Code: "UPSTREAM_UNAVAILABLE", Message: sanitizeRequestError(err)}
	}
	if int64(len(body)) > maxBytes {
		return Response{}, &Error{Code: "RESPONSE_TOO_LARGE", Message: fmt.Sprintf("upstream response exceeds %d bytes", maxBytes)}
	}
	if len(body) == 0 {
		return Response{}, &Error{Code: "EMPTY_RESPONSE", Message: "upstream returned an empty body"}
	}
	if !utf8.Valid(body) {
		return Response{}, &Error{Code: "INVALID_ENCODING", Message: "upstream body is not valid UTF-8"}
	}
	lowerTrimmed := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(string(body), "\uFEFF")))
	if strings.HasPrefix(lowerTrimmed, "<!doctype html") || strings.HasPrefix(lowerTrimmed, "<html") {
		return Response{}, &Error{Code: "INVALID_CONTENT_TYPE", Message: "upstream returned an HTML page"}
	}
	return Response{
		StatusCode:   resp.StatusCode,
		Body:         body,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, nil
}

// AsError unwraps a fetch error from an error chain.
func AsError(err error, target **Error) bool {
	for err != nil {
		if fe, ok := err.(*Error); ok {
			*target = fe
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func sanitizeRequestError(err error) string {
	for {
		var urlErr *url.Error
		if !errors.As(err, &urlErr) || urlErr.Err == nil {
			break
		}
		err = urlErr.Err
	}
	return err.Error()
}

func (c *Client) buildTransport() http.RoundTripper {
	if c.transport != nil {
		return c.transport
	}
	c.transportOnce.Do(func() {
		c.defaultRT = newSafeTransport(false, c.lookupIP)
	})
	return c.defaultRT
}

// NewSafeTransport constructs an http.Transport with SSRF defenses: no proxy,
// public-IP-only DNS validation, and IP-pinned dialing preserving TLS SNI.
// When allowCustomHTTPSPort is false, only port 443 is permitted.
func NewSafeTransport(allowCustomHTTPSPort bool) *http.Transport {
	return newSafeTransport(allowCustomHTTPSPort, nil)
}

func newSafeTransport(allowCustomHTTPSPort bool, lookupFn func(ctx context.Context, host string) ([]net.IPAddr, error)) *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, &Error{Code: "INVALID_URL", Message: "invalid dial address"}
			}
			if !allowCustomHTTPSPort && port != "443" {
				return nil, &Error{Code: "SSRF_BLOCKED", Message: "only HTTPS port 443 is allowed"}
			}
			ips, err := resolvePublicIPsWith(ctx, host, lookupFn)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("no public IP resolved for %s", host)
			}
			return nil, lastErr
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
}

// ValidateURL enforces HTTPS, no userinfo, and port 443 only.
func ValidateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return &Error{Code: "INVALID_URL", Message: "invalid URL"}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return &Error{Code: "HTTPS_REQUIRED", Message: "only https:// URLs are supported"}
	}
	if u.User != nil {
		return &Error{Code: "INVALID_URL", Message: "URL userinfo is not allowed"}
	}
	if port := u.Port(); port != "" && port != "443" {
		return &Error{Code: "SSRF_BLOCKED", Message: "only default HTTPS port 443 is allowed"}
	}
	host := u.Hostname()
	if host == "" {
		return &Error{Code: "INVALID_URL", Message: "URL host is required"}
	}
	if ip := net.ParseIP(host); ip != nil && IsBlockedIP(ip) {
		return &Error{Code: "SSRF_BLOCKED", Message: "local, private, or non-public address is blocked"}
	}
	return nil
}

func (c *Client) resolvePublicIPs(ctx context.Context, host string) ([]net.IP, error) {
	return resolvePublicIPsWith(ctx, host, c.lookupIP)
}

func resolvePublicIPsWith(ctx context.Context, host string, lookup func(ctx context.Context, host string) ([]net.IPAddr, error)) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return nil, &Error{Code: "SSRF_BLOCKED", Message: "local, private, or non-public address is blocked"}
		}
		return []net.IP{ip}, nil
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	addrList, err := lookup(ctx, host)
	if err != nil {
		return nil, &Error{Code: "UPSTREAM_UNAVAILABLE", Message: "DNS lookup failed: " + err.Error()}
	}
	if len(addrList) == 0 {
		return nil, &Error{Code: "UPSTREAM_UNAVAILABLE", Message: "DNS lookup returned no addresses"}
	}
	ips := make([]net.IP, 0, len(addrList))
	for _, addr := range addrList {
		if IsBlockedIP(addr.IP) {
			return nil, &Error{Code: "SSRF_BLOCKED", Message: "local, private, or non-public address is blocked"}
		}
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

var blockedPrefixes = []netip.Prefix{
	// IPv4 special-purpose ranges
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local / cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC1918
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC1918
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved + broadcast
	// IPv6 special-purpose ranges
	netip.MustParsePrefix("::/96"),           // unspecified + deprecated IPv4-compatible
	netip.MustParsePrefix("::1/128"),         // loopback
	netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use
	netip.MustParsePrefix("100::/64"),        // discard-only
	netip.MustParsePrefix("2001::/32"),       // Teredo
	netip.MustParsePrefix("2001:2::/48"),     // benchmarking
	netip.MustParsePrefix("2001:20::/28"),    // ORCHIDv2
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4
	netip.MustParsePrefix("fc00::/7"),        // ULA
	netip.MustParsePrefix("fe80::/10"),       // link-local
	netip.MustParsePrefix("ff00::/8"),        // multicast
}

// IsBlockedIP reports whether an IP is loopback, private, link-local,
// multicast, unspecified, documentation, CGNAT, NAT64, 6to4, Teredo, or otherwise non-public.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || !ip.IsGlobalUnicast() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
