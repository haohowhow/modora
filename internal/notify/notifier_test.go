package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestValidateURLAndMaskURL(t *testing.T) {
	if err := ValidateURL("https://api.day.app/secret-key/"); err != nil {
		t.Fatalf("valid bark url rejected: %v", err)
	}
	if err := ValidateURL("https://hooks.example.com:8443/notify?token=abc"); err != nil {
		t.Fatalf("valid webhook url rejected: %v", err)
	}
	for _, bad := range []string{
		"http://api.day.app/key",
		"https://127.0.0.1/hook",
		"https://10.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://user:pass@example.com/hook",
		"not-a-url",
	} {
		if err := ValidateURL(bad); err == nil {
			t.Errorf("expected error for invalid URL %q", bad)
		}
	}
	if got := MaskURL("https://api.day.app/super-secret-device-key/extra?foo=bar"); got != "https://api.day.app/••••••" {
		t.Fatalf("MaskURL = %q", got)
	}
	if got := MaskURL(""); got != "" {
		t.Fatalf("MaskURL empty = %q", got)
	}
}

func TestWantsEventAndSend(t *testing.T) {
	cfg := Config{
		Enabled:    true,
		BarkURL:    "https://api.day.app/device-key",
		WebhookURL: "https://hooks.example.com/modora",
		Events:     []string{EventPublish, EventAutoPause},
	}
	if !WantsEvent(cfg, EventPublish) || WantsEvent(cfg, EventRollback) {
		t.Fatal("WantsEvent mismatch")
	}
	disabled := cfg
	disabled.Enabled = false
	if WantsEvent(disabled, EventPublish) {
		t.Fatal("disabled config must not want events")
	}

	seen := map[string]map[string]string{}
	sender := &HTTPClientSender{
		Timeout: 2 * time.Second,
		transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			var payload map[string]string
			_ = json.Unmarshal(raw, &payload)
			seen[req.URL.Host] = payload
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     make(http.Header),
			}, nil
		}),
	}
	results := sender.Send(context.Background(), cfg, Message{
		Event:     EventPublish,
		Title:     "已发布版本",
		Body:      "日常订阅 #3",
		Timestamp: time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC),
	})
	if len(results) != 2 || !results[0].Success || !results[1].Success {
		t.Fatalf("Send results = %+v", results)
	}
	if seen["api.day.app"]["group"] != "Modora" || seen["api.day.app"]["title"] != "已发布版本" {
		t.Fatalf("bark payload = %+v", seen["api.day.app"])
	}
	if seen["hooks.example.com"]["source"] != "modora" || seen["hooks.example.com"]["event"] != EventPublish {
		t.Fatalf("webhook payload = %+v", seen["hooks.example.com"])
	}
}

func TestSendSanitizesURLErrors(t *testing.T) {
	barkSecret := "bark_secret_key_999"
	hookSecret := "hook_secret_tok_888"
	cfg := Config{
		Enabled:    true,
		BarkURL:    "https://api.day.app/" + barkSecret,
		WebhookURL: "https://hooks.example.com/notify?token=" + hookSecret,
		Events:     []string{EventPublish},
	}
	sender := &HTTPClientSender{
		Timeout: time.Second,
		transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: errors.New("connection refused")}
		}),
	}
	results := sender.Send(context.Background(), cfg, Message{Event: EventPublish, Title: "t", Body: "b"})
	if len(results) != 2 {
		t.Fatalf("results = %+v", results)
	}
	for _, res := range results {
		if res.Success {
			t.Fatalf("expected failure for %s", res.Channel)
		}
		if strings.Contains(res.Error, barkSecret) || strings.Contains(res.Error, hookSecret) {
			t.Fatalf("channel %s leaked secret in error: %q", res.Channel, res.Error)
		}
	}
}
