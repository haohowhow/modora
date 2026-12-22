// Package notify sends SSRF-protected Bark and Webhook notifications for
// Modora release and unattended-mode lifecycle events.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"modora.local/server/internal/fetch"
)

// Supported notification event identifiers.
const (
	EventCandidateDetected = "candidate_detected"
	EventAutoPublish       = "auto_publish"
	EventAutoPause         = "auto_pause"
	EventPublish           = "publish"
	EventRollback          = "rollback"
	EventError             = "error"
)

// AllEvents lists all supported notification events in display order.
var AllEvents = []string{
	EventCandidateDetected,
	EventAutoPublish,
	EventAutoPause,
	EventPublish,
	EventRollback,
	EventError,
}

// Config stores notification destinations and event subscriptions.
type Config struct {
	Enabled    bool     `json:"enabled"`
	BarkURL    string   `json:"barkUrl,omitempty"`
	WebhookURL string   `json:"webhookUrl,omitempty"`
	Events     []string `json:"events"`
}

// Message describes a notification event payload.
type Message struct {
	Event     string    `json:"event"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Timestamp time.Time `json:"timestamp"`
}

// ChannelResult reports delivery outcome for a single notification channel.
type ChannelResult struct {
	Channel string `json:"channel"`
	Success bool   `json:"success"`
	Status  int    `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Sender dispatches notification messages to configured channels.
type Sender interface {
	Send(ctx context.Context, cfg Config, msg Message) []ChannelResult
}

// HTTPClientSender delivers Bark and Webhook messages over SSRF-protected HTTPS.
type HTTPClientSender struct {
	Timeout   time.Duration
	transport http.RoundTripper
}

// NewHTTPClientSender constructs a default SSRF-safe notification sender.
func NewHTTPClientSender() *HTTPClientSender {
	return &HTTPClientSender{
		Timeout:   5 * time.Second,
		transport: fetch.NewSafeTransport(true),
	}
}

// ValidateURL verifies that a notification target uses HTTPS, has no userinfo,
// and does not point at a literal loopback/private/non-public IP address.
func ValidateURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return errors.New("通知地址格式无效")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("通知地址仅支持 https://")
	}
	if u.User != nil {
		return errors.New("通知地址不允许包含用户名或密码")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("通知地址缺少主机名")
	}
	if ip := net.ParseIP(host); ip != nil && fetch.IsBlockedIP(ip) {
		return errors.New("通知地址不允许指向本地或内网 IP")
	}
	return nil
}

// MaskURL keeps the scheme and host while masking the path and query string.
func MaskURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "https://••••••"
	}
	return u.Scheme + "://" + u.Host + "/••••••"
}

// IsValidEvent reports whether event is a known notification event name.
func IsValidEvent(event string) bool {
	for _, known := range AllEvents {
		if known == event {
			return true
		}
	}
	return false
}

// WantsEvent reports whether cfg subscribes to event.
func WantsEvent(cfg Config, event string) bool {
	if !cfg.Enabled {
		return false
	}
	for _, ev := range cfg.Events {
		if ev == event {
			return true
		}
	}
	return false
}

// Send posts msg to Bark and/or Webhook when configured.
func (s *HTTPClientSender) Send(ctx context.Context, cfg Config, msg Message) []ChannelResult {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	transport := s.transport
	if transport == nil {
		transport = fetch.NewSafeTransport(true)
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if err := ValidateURL(next.URL.String()); err != nil {
				return err
			}
			next.Header.Del("Authorization")
			next.Header.Del("Cookie")
			return nil
		},
	}

	ts := msg.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	results := make([]ChannelResult, 0, 2)
	if barkURL := strings.TrimSpace(cfg.BarkURL); barkURL != "" {
		payload := map[string]string{
			"title": msg.Title,
			"body":  msg.Body,
			"group": "Modora",
		}
		results = append(results, postJSON(ctx, client, "bark", barkURL, payload))
	}
	if webhookURL := strings.TrimSpace(cfg.WebhookURL); webhookURL != "" {
		payload := map[string]string{
			"source":    "modora",
			"event":     msg.Event,
			"title":     msg.Title,
			"body":      msg.Body,
			"timestamp": ts.UTC().Format(time.RFC3339),
		}
		results = append(results, postJSON(ctx, client, "webhook", webhookURL, payload))
	}
	return results
}

func postJSON(ctx context.Context, client *http.Client, channel, targetURL string, payload any) ChannelResult {
	if err := ValidateURL(targetURL); err != nil {
		return ChannelResult{Channel: channel, Success: false, Error: err.Error()}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ChannelResult{Channel: channel, Success: false, Error: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return ChannelResult{Channel: channel, Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Modora/0.1")

	resp, err := client.Do(req)
	if err != nil {
		unwrapped := err
		for {
			var urlErr *url.Error
			if !errors.As(unwrapped, &urlErr) || urlErr.Err == nil {
				break
			}
			unwrapped = urlErr.Err
		}
		return ChannelResult{Channel: channel, Success: false, Error: unwrapped.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return ChannelResult{Channel: channel, Success: true, Status: resp.StatusCode}
	}
	return ChannelResult{
		Channel: channel,
		Success: false,
		Status:  resp.StatusCode,
		Error:   fmt.Sprintf("HTTP %d", resp.StatusCode),
	}
}
