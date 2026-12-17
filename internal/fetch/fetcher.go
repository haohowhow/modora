// Package fetch implements SSRF-protected HTTPS module fetching, conditional
// caching (ETag/Last-Modified), size limits, and concurrency bounds.
package fetch

import (
	"context"
	"errors"
	"time"
)

const (
	DefaultTimeout      = 30 * time.Second
	DefaultMaxBytes     = 2 * 1024 * 1024 // 2 MiB after decompression
	DefaultMaxRedirects = 5
	DefaultConcurrency  = 5
)

// ErrNotImplemented is returned until M2 implements guarded upstream fetching.
var ErrNotImplemented = errors.New("upstream fetcher not yet implemented (scheduled for M2)")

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

// Client is the placeholder implementation wired during M0.
type Client struct {
	Timeout      time.Duration
	MaxBytes     int64
	MaxRedirects int
}

// NewClient constructs a Client with safe defaults per Section 7 of DEVELOPMENT.md.
func NewClient() *Client {
	return &Client{
		Timeout:      DefaultTimeout,
		MaxBytes:     DefaultMaxBytes,
		MaxRedirects: DefaultMaxRedirects,
	}
}

// Fetch implements Fetcher.
func (c *Client) Fetch(_ context.Context, _ Request) (Response, error) {
	return Response{}, ErrNotImplemented
}
