package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/surge"
	"modora.local/server/migrations"
)

type m6HTTPFakeNotifier struct{}

func (m6HTTPFakeNotifier) Send(_ context.Context, cfg notify.Config, _ notify.Message) []notify.ChannelResult {
	var res []notify.ChannelResult
	if cfg.BarkURL != "" {
		res = append(res, notify.ChannelResult{Channel: "bark", Success: true, Status: 200})
	}
	if cfg.WebhookURL != "" {
		res = append(res, notify.ChannelResult{Channel: "webhook", Success: true, Status: 200})
	}
	return res
}

func TestM6EndpointsMCPLogRedactionAndAssets(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "m6api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("m6-http-test-master-key-32bytes!"))
	fetcher := &apiFakeFetcher{body: []byte("console.log('hi');\n")}
	relSvc := release.NewService(st.DB(), box, fetcher, release.Options{
		PublicURL: "https://modora.example.com",
		Clock:     time.Now,
		Notifier:  m6HTTPFakeNotifier{},
	})
	authSvc := auth.NewService(st.DB(), nil)
	if err := authSvc.InitAdmin(context.Background(), "", "password123"); err != nil {
		t.Fatal(err)
	}
	mcpSrv := mcp.NewServer(relSvc, "0.1.0-test")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	router := NewRouter(Options{
		Build:   config.BuildInfo{Version: "test"},
		Store:   st,
		Box:     box,
		Logger:  logger,
		Auth:    authSvc,
		Release: relSvc,
		MCP:     mcpSrv,
	})

	client := &apiTestClient{t: t, router: router}
	loginRec := client.do(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "password123"}, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			client.cookie = ck.Value
		}
	}
	var loginPayload struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginPayload)
	client.csrfToken = loginPayload.CSRFToken

	// Import module with external script and create tvOS subscription.
	var mod release.ModuleInstance
	client.doJSON(http.MethodPost, "/api/v1/modules", map[string]string{
		"kind":       "text",
		"rawContent": "#!name=ScriptMod\n[Script]\ndemo = type=generic, script-path=https://cdn.example.com/demo.js\n[Rule]\nDOMAIN,a.example.com,DIRECT\n",
	}, nil, http.StatusCreated, &mod)
	var subResp release.CreateSubscriptionResponse
	client.doJSON(http.MethodPost, "/api/v1/subscriptions", map[string]string{
		"name": "Living Room TV", "slug": "living-tv", "platform": "tvos", "coreVersion": "5.24", "autoPublishPolicy": "manual",
	}, nil, http.StatusCreated, &subResp)
	subID := subResp.Subscription.ID

	var sub release.Subscription
	client.doJSON(http.MethodPut, "/api/v1/subscriptions/"+subID+"/members", map[string]any{
		"members": []map[string]any{{"instanceId": mod.ID, "position": 0, "enabled": true, "overrides": map[string]string{}}},
	}, map[string]string{"If-Match": itoaTest(subResp.Subscription.DraftRevision)}, http.StatusOK, &sub)

	// Overrides endpoint.
	client.doJSON(http.MethodPut, "/api/v1/subscriptions/"+subID+"/overrides", map[string]any{
		"overrides": []surge.OverrideRule{
			{ID: "ov1", Enabled: true, Section: "Rule", Action: "append", Value: "DOMAIN,ov.example.com,REJECT", Comment: "ov"},
		},
	}, map[string]string{"If-Match": itoaTest(sub.DraftRevision)}, http.StatusOK, &sub)
	if len(sub.Overrides) != 1 {
		t.Fatalf("overrides not saved: %+v", sub)
	}

	// Script listing & locking & /sub-asset/ download + log redaction.
	var scripts []release.SubscriptionScriptView
	client.doJSON(http.MethodGet, "/api/v1/subscriptions/"+subID+"/scripts", nil, nil, http.StatusOK, &scripts)
	if len(scripts) != 1 {
		t.Fatalf("scripts = %+v", scripts)
	}
	var lock release.ScriptLockRecord
	client.doJSON(http.MethodPost, "/api/v1/subscriptions/"+subID+"/scripts/lock", map[string]any{
		"scriptName": scripts[0].ScriptName, "originalUrl": scripts[0].OriginalURL,
	}, nil, http.StatusOK, &lock)

	u, _ := url.Parse(lock.PinnedURL)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	assetToken := parts[1]
	req := httptest.NewRequest(http.MethodGet, u.RequestURI(), nil)
	dlRec := httptest.NewRecorder()
	router.ServeHTTP(dlRec, req)
	if dlRec.Code != http.StatusOK || !strings.Contains(dlRec.Body.String(), "console.log('hi')") {
		t.Fatalf("asset download = %d body=%s", dlRec.Code, dlRec.Body.String())
	}
	if strings.Contains(logBuf.String(), assetToken) || !strings.Contains(logBuf.String(), "/sub-asset/[REDACTED]/") {
		t.Fatalf("asset token not redacted in logs:\n%s", logBuf.String())
	}
	// Delete lock.
	client.doJSON(http.MethodDelete, "/api/v1/subscriptions/"+subID+"/scripts/"+lock.ID, nil, nil, http.StatusNoContent, nil)

	// Notifications endpoints.
	var notifView release.NotificationConfigView
	bark := "https://api.day.app/secret-bark-xyz"
	client.doJSON(http.MethodPut, "/api/v1/notifications", map[string]any{
		"enabled": true, "barkUrl": bark, "events": []string{notify.EventPublish},
	}, nil, http.StatusOK, &notifView)
	if !notifView.BarkConfigured || notifView.BarkURL != "https://api.day.app/••••••" {
		t.Fatalf("notifView = %+v", notifView)
	}
	var testResults []notify.ChannelResult
	client.doJSON(http.MethodPost, "/api/v1/notifications/test", nil, nil, http.StatusOK, &testResults)
	if len(testResults) != 1 || !testResults[0].Success {
		t.Fatalf("testResults = %+v", testResults)
	}

	// MCP over HTTP with scoped read-only Bearer token.
	var tokenResp struct {
		OneTimeSecret string `json:"oneTimeSecret"`
	}
	client.doJSON(http.MethodPost, "/api/v1/tokens", map[string]any{
		"name": "mcp-read", "scopes": []string{"read"}, "expiresInDays": 7,
	}, nil, http.StatusCreated, &tokenResp)
	callMCP := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tokenResp.OneTimeSecret)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	listRec := callMCP(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_modules","arguments":{}}}`)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "ScriptMod") {
		t.Fatalf("MCP list_modules = %d body=%s", listRec.Code, listRec.Body.String())
	}
	pubRec := callMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"publish","arguments":{"subscription_id":"x","preview_id":"y","expected_input_digest":"a","expected_artifact_digest":"b"}}}`)
	if pubRec.Code != http.StatusOK || !strings.Contains(pubRec.Body.String(), "FORBIDDEN") {
		t.Fatalf("MCP publish should be FORBIDDEN for read token: %d body=%s", pubRec.Code, pubRec.Body.String())
	}
	_ = fetch.DefaultMaxBytes
}
