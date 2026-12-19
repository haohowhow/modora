package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

func setupMCPTest(t *testing.T) (*Server, *release.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("mcp-test-master-key-32-bytes-ok!"))
	relSvc := release.NewService(st.DB(), box, nil, release.Options{
		PublicURL: "https://modora.example.com",
		Clock:     time.Now,
	})
	return NewServer(relSvc, "0.1.0-test"), relSvc
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "inputs", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func callRPC(t *testing.T, srv *Server, method string, params any, scopes []string) rpcResponse {
	t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	raw, _ := json.Marshal(req)
	respBytes, isNotif := srv.HandleRequest(context.Background(), raw, "agent", scopes)
	if isNotif {
		t.Fatalf("unexpected notification response for %s", method)
	}
	var resp rpcResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("decode rpc response: %v (%s)", err, respBytes)
	}
	return resp
}

func decodeToolResult(t *testing.T, resp rpcResponse) toolCallResult {
	t.Helper()
	raw, _ := json.Marshal(resp.Result)
	var out toolCallResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode toolCallResult: %v (%s)", err, raw)
	}
	return out
}

func TestMCPAgentWorkflowAndScopeEnforcement(t *testing.T) {
	srv, relSvc := setupMCPTest(t)
	ctx := context.Background()

	// Seed modules A, B and Daily subscription with Release #1.
	modA, err := relSvc.ImportText(ctx, "admin", release.ImportTextRequest{Kind: "text", RawContent: readFixture(t, "a.sgmodule")})
	if err != nil {
		t.Fatal(err)
	}
	modB, err := relSvc.ImportText(ctx, "admin", release.ImportTextRequest{Kind: "text", RawContent: readFixture(t, "b.sgmodule")})
	if err != nil {
		t.Fatal(err)
	}
	subResp, err := relSvc.CreateSubscription(ctx, "admin", "Modora Daily", "daily", "ios", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := relSvc.UpdateSubscriptionMembers(ctx, "admin", subResp.Subscription.ID, []release.SubscriptionMember{
		{InstanceID: modA.ID, Enabled: true, Overrides: map[string]string{}},
		{InstanceID: modB.ID, Enabled: true, Overrides: map[string]string{}},
	}, subResp.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := relSvc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	pub1, err := relSvc.PublishRelease(ctx, "admin", sub.ID, release.PublishRequest{
		PreviewID: p1.ID, ExpectedInputDigest: p1.InputDigest, ExpectedArtifactDigest: p1.ArtifactDigest,
	})
	if err != nil {
		t.Fatal(err)
	}

	// initialize and tools/list.
	initResp := callRPC(t, srv, "initialize", map[string]any{}, []string{"read"})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}
	listResp := callRPC(t, srv, "tools/list", nil, []string{"read"})
	if listResp.Error != nil || !strings.Contains(string(mustJSON(listResp.Result)), "remove_member") {
		t.Fatalf("tools/list = %+v", listResp)
	}

	// Read-only scope denied write_draft tools.
	denied := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name":      "remove_member",
		"arguments": map[string]any{"subscription_id": sub.ID, "instance_id": modA.ID, "if_match_revision": sub.DraftRevision},
	}, []string{"read"}))
	if !denied.IsError || !strings.Contains(denied.Content[0].Text, "FORBIDDEN") {
		t.Fatalf("expected FORBIDDEN for read token calling remove_member, got %+v", denied)
	}

	// Full agent workflow: remove A from daily subscription (without archiving A!), preview, publish, rollback.
	rmRes := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name":      "remove_member",
		"arguments": map[string]any{"subscription_id": sub.ID, "instance_id": modA.ID, "if_match_revision": sub.DraftRevision},
	}, []string{"read", "write_draft"}))
	if rmRes.IsError {
		t.Fatalf("remove_member failed: %+v", rmRes)
	}
	// Module A must still exist in the global library!
	if _, err := relSvc.GetModule(ctx, modA.ID); err != nil {
		t.Fatalf("remove_member must not archive global module A: %v", err)
	}

	prevRes := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name":      "preview",
		"arguments": map[string]any{"subscription_id": sub.ID},
	}, []string{"read", "write_draft"}))
	if prevRes.IsError {
		t.Fatalf("preview failed: %+v", prevRes)
	}
	var preview release.SubscriptionPreview
	if err := json.Unmarshal([]byte(prevRes.Content[0].Text), &preview); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(preview.Artifact, "a.example.com") {
		t.Fatalf("removed module A still present in preview:\n%s", preview.Artifact)
	}

	// write_draft scope denied publish.
	pubDenied := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name": "publish",
		"arguments": map[string]any{
			"subscription_id":          sub.ID,
			"preview_id":               preview.ID,
			"expected_input_digest":    preview.InputDigest,
			"expected_artifact_digest": preview.ArtifactDigest,
		},
	}, []string{"read", "write_draft"}))
	if !pubDenied.IsError || !strings.Contains(pubDenied.Content[0].Text, "FORBIDDEN") {
		t.Fatalf("expected FORBIDDEN for publish without publish scope: %+v", pubDenied)
	}

	// Publish with publish scope succeeds.
	pubRes := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name": "publish",
		"arguments": map[string]any{
			"subscription_id":          sub.ID,
			"preview_id":               preview.ID,
			"expected_input_digest":    preview.InputDigest,
			"expected_artifact_digest": preview.ArtifactDigest,
			"idempotency_key":          "mcp-pub-1",
		},
	}, []string{"read", "write_draft", "publish"}))
	if pubRes.IsError {
		t.Fatalf("publish failed: %+v", pubRes)
	}

	// Rollback without rollback scope is denied, with rollback scope succeeds.
	rbDenied := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name":      "rollback",
		"arguments": map[string]any{"subscription_id": sub.ID, "release_id": pub1.Release.ID},
	}, []string{"read", "write_draft", "publish"}))
	if !rbDenied.IsError || !strings.Contains(rbDenied.Content[0].Text, "FORBIDDEN") {
		t.Fatalf("expected FORBIDDEN for rollback without scope: %+v", rbDenied)
	}
	rbOK := decodeToolResult(t, callRPC(t, srv, "tools/call", map[string]any{
		"name":      "rollback",
		"arguments": map[string]any{"subscription_id": sub.ID, "release_id": pub1.Release.ID},
	}, []string{"read", "rollback"}))
	if rbOK.IsError {
		t.Fatalf("rollback failed: %+v", rbOK)
	}

	// Stdio transport smoke test (must ignore notifications and emit only JSON-RPC lines).
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_modules","arguments":{}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := srv.ServeStdio(ctx, strings.NewReader(input), &out, "stdio-agent", []string{"read"}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("ServeStdio emitted %d lines, want 2:\n%s", len(lines), out.String())
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
