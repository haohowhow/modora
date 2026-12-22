package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/httpapi"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/unattended"
	"modora.local/server/migrations"
)

const sampleModuleA = `#!name=AdGuard Lite
#!desc=Sample test module
#!arguments=policy:REJECT,label:default

[Rule]
DOMAIN,ads.example.com,{{{policy}}}
DOMAIN,tracker.example.com,{{{policy}}}
`

const sampleModuleB = `#!name=Helper Rewrite
#!desc=Second test module

[Rule]
DOMAIN-SUFFIX,telemetry.example.com,REJECT
`

type stubFetcher struct {
	bodies map[string]string
}

func (f *stubFetcher) Fetch(_ context.Context, req fetch.Request) (fetch.Response, error) {
	if body, ok := f.bodies[req.URL]; ok {
		return fetch.Response{
			StatusCode: http.StatusOK,
			Body:       []byte(body),
			ETag:       `"etag-1"`,
		}, nil
	}
	return fetch.Response{}, &fetch.Error{Code: "UPSTREAM_NOT_FOUND", Message: "not found"}
}

type stubNotifier struct{}

func (s *stubNotifier) Send(_ context.Context, cfg notify.Config, _ notify.Message) []notify.ChannelResult {
	out := make([]notify.ChannelResult, 0)
	if cfg.BarkURL != "" {
		out = append(out, notify.ChannelResult{Channel: "bark", Success: true, Status: 200})
	}
	if cfg.WebhookURL != "" {
		out = append(out, notify.ChannelResult{Channel: "webhook", Success: true, Status: 200})
	}
	return out
}

type cliTestEnv struct {
	t          *testing.T
	dir        string
	dbPath     string
	keyFile    string
	server     *httptest.Server
	store      *store.Store
	fullToken  string
	readToken  string
	draftToken string
	fetcher    *stubFetcher
	notifier   *stubNotifier
}

func newCLITestEnv(t *testing.T) *cliTestEnv {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "modora.db")
	keyFile := filepath.Join(dir, "master.key")
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(rawKey)+"\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}

	box, err := secret.Load(keyFile)
	if err != nil {
		t.Fatalf("load secret box: %v", err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := st.VerifyOrInitKeyCanary(ctx, box, true); err != nil {
		t.Fatalf("verify canary: %v", err)
	}

	authSvc := auth.NewService(st.DB(), time.Now)
	if err := authSvc.InitAdmin(ctx, "admin", "super-secret-pass"); err != nil {
		t.Fatalf("init admin: %v", err)
	}
	_, fullToken, err := authSvc.CreateAPIToken(ctx, "admin", "full-bot", []string{"read", "write_draft", "publish", "rollback"}, nil)
	if err != nil {
		t.Fatalf("create full token: %v", err)
	}
	_, readToken, err := authSvc.CreateAPIToken(ctx, "admin", "read-bot", []string{"read"}, nil)
	if err != nil {
		t.Fatalf("create read token: %v", err)
	}
	_, draftToken, err := authSvc.CreateAPIToken(ctx, "admin", "draft-bot", []string{"read", "write_draft"}, nil)
	if err != nil {
		t.Fatalf("create draft token: %v", err)
	}

	fetcher := &stubFetcher{
		bodies: map[string]string{
			"https://modules.example.test/a.sgmodule": sampleModuleA,
			"https://modules.example.test/b.sgmodule": sampleModuleB,
		},
	}
	notifier := &stubNotifier{}

	releaseSvc := release.NewService(st.DB(), box, fetcher, release.Options{
		PublicURL:      "https://modora.example.test",
		RetainReleases: 10,
		CheckInterval:  time.Hour,
		Clock:          time.Now,
		Notifier:       notifier,
	})
	unattRepo := unattended.NewRepository(st.DB())
	if _, err := unattRepo.EnsureMode(ctx, false, time.Now().UTC()); err != nil {
		t.Fatalf("ensure unattended mode: %v", err)
	}
	unattSvc := unattended.NewService(unattRepo, unattended.Options{Interval: time.Hour})
	_ = unattSvc.RegisterRunner(releaseSvc.SourceRefreshRunner())
	_ = unattSvc.RegisterRunner(releaseSvc.AutoPublishRunner())

	router := httpapi.NewRouter(httpapi.Options{
		Build:      config.BuildInfo{Version: "test-1.0", Commit: "abc123", BuildTime: "2026-12-19T00:00:00Z"},
		Store:      st,
		KeyFile:    keyFile,
		Box:        box,
		Unattended: unattSvc,
		Auth:       authSvc,
		Release:    releaseSvc,
		MCP:        mcp.NewServer(releaseSvc, "test-1.0"),
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	return &cliTestEnv{
		t:          t,
		dir:        dir,
		dbPath:     dbPath,
		keyFile:    keyFile,
		server:     srv,
		store:      st,
		fullToken:  fullToken,
		readToken:  readToken,
		draftToken: draftToken,
		fetcher:    fetcher,
		notifier:   notifier,
	}
}

func (e *cliTestEnv) exec(envMap map[string]string, stdin string, args ...string) (int, string, string) {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(k string) string {
			if envMap != nil {
				return envMap[k]
			}
			return ""
		},
		DirectOptions: func(opts DirectOptions) DirectOptions {
			opts.Fetcher = e.fetcher
			opts.Notifier = e.notifier
			return opts
		},
	}
	code := app.Run(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

func decodeMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("failed to decode JSON: %v\nraw:\n%s", err, raw)
	}
	return m
}

func TestHTTPModeFullWorkflow(t *testing.T) {
	env := newCLITestEnv(t)
	httpEnv := map[string]string{
		"MODORA_URL":       env.server.URL,
		"MODORA_API_TOKEN": env.fullToken,
	}

	// 1. Status & Meta (also test global flag --compact and `ctl` alias)
	code, out, errOut := env.exec(httpEnv, "", "status", "--compact")
	if code != ExitOK {
		t.Fatalf("status failed: code=%d stderr=%s", code, errOut)
	}
	if strings.Contains(strings.TrimSpace(out), "\n") {
		t.Fatalf("expected single-line compact JSON, got: %s", out)
	}
	stMap := decodeMap(t, out)
	if stMap["ok"] != true || stMap["mode"] != "http" {
		t.Fatalf("unexpected status: %v", stMap)
	}

	code, out, errOut = env.exec(httpEnv, "", "ctl", "meta")
	if code != ExitOK {
		t.Fatalf("meta failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["version"] != "test-1.0" {
		t.Fatalf("unexpected meta: %s", out)
	}

	// 2. Import modules via --text, --stdin, and --source-url
	code, out, errOut = env.exec(httpEnv, "", "module", "import", "--text", sampleModuleA, "--alias", "AdGuard")
	if code != ExitOK {
		t.Fatalf("module import text failed: code=%d stderr=%s", code, errOut)
	}
	modA := decodeMap(t, out)
	modAID := modA["id"].(string)

	code, out, errOut = env.exec(httpEnv, sampleModuleB, "module", "import", "--stdin", "--alias", "Helper")
	if code != ExitOK {
		t.Fatalf("module import stdin failed: code=%d stderr=%s", code, errOut)
	}
	modBID := decodeMap(t, out)["id"].(string)

	code, out, errOut = env.exec(httpEnv, "", "module", "import", "--source-url", "https://modules.example.test/b.sgmodule", "--alias", "RemoteHelper")
	if code != ExitOK {
		t.Fatalf("module import url failed: code=%d stderr=%s", code, errOut)
	}
	remoteMod := decodeMap(t, out)
	if remoteMod["alias"] != "RemoteHelper" {
		t.Fatalf("expected alias RemoteHelper, got %v", remoteMod["alias"])
	}
	remoteModID := remoteMod["id"].(string)

	// List modules with --summary
	code, out, errOut = env.exec(httpEnv, "", "module", "list", "--summary")
	if code != ExitOK {
		t.Fatalf("module list failed: code=%d stderr=%s", code, errOut)
	}
	listRes := decodeMap(t, out)
	if int(listRes["total"].(float64)) != 3 {
		t.Fatalf("expected 3 modules, got %v", listRes["total"])
	}
	firstItem := listRes["items"].([]any)[0].(map[string]any)
	if firstItem["rawContent"] != "" {
		t.Fatalf("expected empty rawContent in --summary mode")
	}

	// Clone & archive
	code, out, errOut = env.exec(httpEnv, "", "module", "clone", modAID, "--alias", "AdGuard Clone")
	if code != ExitOK {
		t.Fatalf("module clone failed: code=%d stderr=%s", code, errOut)
	}
	cloneID := decodeMap(t, out)["id"].(string)

	code, out, errOut = env.exec(httpEnv, "", "module", "archive", cloneID)
	if code != ExitOK {
		t.Fatalf("module archive failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["archived"] != true {
		t.Fatalf("unexpected archive response: %s", out)
	}

	// Update module arguments
	code, out, errOut = env.exec(httpEnv, "", "module", "set-args", modAID, "--set", "policy=DIRECT", "--set", "label=")
	if code != ExitOK {
		t.Fatalf("module set-args failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "module", "args", modAID)
	if code != ExitOK {
		t.Fatalf("module args failed: code=%d stderr=%s", code, errOut)
	}
	argsRes := decodeMap(t, out)
	if int(argsRes["total"].(float64)) != 2 {
		t.Fatalf("expected 2 args, got %v", argsRes)
	}

	// 3. Create subscription, add/remove members, add/remove overrides, preview, publish, rollback, download
	code, out, errOut = env.exec(httpEnv, "", "sub", "create", "--name", "Daily iOS", "--slug", "daily-ios", "--platform", "ios", "--auto-publish", "manual")
	if code != ExitOK {
		t.Fatalf("sub create failed: code=%d stderr=%s", code, errOut)
	}
	subCreate := decodeMap(t, out)
	subObj := subCreate["subscription"].(map[string]any)
	subID := subObj["id"].(string)
	oneTimeURL := subCreate["oneTimeDownloadUrl"].(string)

	// Add members
	code, out, errOut = env.exec(httpEnv, "", "sub", "add-member", subID, modAID)
	if code != ExitOK {
		t.Fatalf("sub add-member A failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "add-member", subID, modBID, "--position", "0")
	if code != ExitOK {
		t.Fatalf("sub add-member B failed: code=%d stderr=%s", code, errOut)
	}
	subAfterAdd := decodeMap(t, out)
	members := subAfterAdd["members"].([]any)
	if len(members) != 2 || members[0].(map[string]any)["instanceId"] != modBID {
		t.Fatalf("expected modB at position 0, got %v", members)
	}

	// Add override
	code, out, errOut = env.exec(httpEnv, "", "sub", "add-override", subID, "--id", "ovr_test", "--section", "Rule", "--action", "append", "--value", "DOMAIN,extra.example.com,REJECT")
	if code != ExitOK {
		t.Fatalf("sub add-override failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "overrides", subID)
	if code != ExitOK {
		t.Fatalf("sub overrides failed: code=%d stderr=%s", code, errOut)
	}
	if len(decodeMap(t, out)["overrides"].([]any)) != 1 {
		t.Fatalf("expected 1 override, got %s", out)
	}

	// Preview (--summary and --out)
	artifactPath := filepath.Join(env.dir, "preview.sgmodule")
	code, out, errOut = env.exec(httpEnv, "", "sub", "preview", subID, "--summary", "--out", artifactPath)
	if code != ExitOK {
		t.Fatalf("sub preview failed: code=%d stderr=%s", code, errOut)
	}
	prevMap := decodeMap(t, out)
	if prevMap["blocked"] != false {
		t.Fatalf("expected unblocked preview, got %s", out)
	}
	artifactBytes, err := os.ReadFile(artifactPath)
	if err != nil || !strings.Contains(string(artifactBytes), "DOMAIN,extra.example.com,REJECT") {
		t.Fatalf("expected override rule in preview artifact, got err=%v content=%s", err, string(artifactBytes))
	}

	// Publish #1 using explicit digests
	code, out, errOut = env.exec(httpEnv, "", "sub", "publish", subID,
		"--preview-id", prevMap["id"].(string),
		"--input-digest", prevMap["inputDigest"].(string),
		"--artifact-digest", prevMap["artifactDigest"].(string),
		"--idempotency-key", "pub-1",
	)
	if code != ExitOK {
		t.Fatalf("sub publish #1 failed: code=%d stderr=%s", code, errOut)
	}
	rel1ID := decodeMap(t, out)["release"].(map[string]any)["id"].(string)

	// Remove member B & Publish #2 using --from-preview
	code, out, errOut = env.exec(httpEnv, "", "sub", "remove-member", subID, modBID)
	if code != ExitOK {
		t.Fatalf("sub remove-member failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "publish", subID, "--from-preview", "--idempotency-key", "pub-2")
	if code != ExitOK {
		t.Fatalf("sub publish #2 failed: code=%d stderr=%s", code, errOut)
	}

	// Releases list (--summary) & pin
	code, out, errOut = env.exec(httpEnv, "", "sub", "releases", subID, "--summary")
	if code != ExitOK {
		t.Fatalf("sub releases failed: code=%d stderr=%s", code, errOut)
	}
	if int(decodeMap(t, out)["total"].(float64)) != 2 {
		t.Fatalf("expected 2 releases, got %s", out)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "pin-release", subID, rel1ID)
	if code != ExitOK {
		t.Fatalf("sub pin-release failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["pinned"] != true {
		t.Fatalf("expected pinned=true, got %s", out)
	}

	// Rollback to release 1
	code, out, errOut = env.exec(httpEnv, "", "sub", "rollback", subID, rel1ID)
	if code != ExitOK {
		t.Fatalf("sub rollback failed: code=%d stderr=%s", code, errOut)
	}

	// Download via token extracted from oneTimeDownloadUrl
	parts := strings.Split(oneTimeURL, "/sub/")
	if len(parts) != 2 {
		t.Fatalf("unexpected download url: %s", oneTimeURL)
	}
	tokSlug := strings.SplitN(parts[1], "/", 2)
	code, out, errOut = env.exec(httpEnv, "", "sub", "download", tokSlug[0], tokSlug[1], "--format", "raw")
	if code != ExitOK {
		t.Fatalf("sub download failed: code=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "telemetry.example.com") {
		t.Fatalf("expected rolled-back release to include module B, got:\n%s", out)
	}

	// 4. Policies, Tokens, Notify, Unattended, Audit, Raw API
	code, out, errOut = env.exec(httpEnv, "", "policy", "set", "DIRECT", "REJECT", "Proxy")
	if code != ExitOK {
		t.Fatalf("policy set failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "policy", "list")
	if code != ExitOK || int(decodeMap(t, out)["total"].(float64)) != 3 {
		t.Fatalf("policy list failed: code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = env.exec(httpEnv, "", "token", "create", "--name", "cli-test", "--scopes", "read")
	if code != ExitOK {
		t.Fatalf("token create failed: code=%d stderr=%s", code, errOut)
	}
	newTokID := decodeMap(t, out)["token"].(map[string]any)["id"].(string)
	code, out, errOut = env.exec(httpEnv, "", "token", "revoke", newTokID)
	if code != ExitOK {
		t.Fatalf("token revoke failed: code=%d stderr=%s", code, errOut)
	}

	code, out, errOut = env.exec(httpEnv, "", "notify", "set", "--enabled=true", "--webhook-url", "https://hooks.example.test/modora", "--events", "publish")
	if code != ExitOK {
		t.Fatalf("notify set failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "notify", "test")
	if code != ExitOK {
		t.Fatalf("notify test failed: code=%d stderr=%s", code, errOut)
	}

	code, out, errOut = env.exec(httpEnv, "", "unattended", "enable")
	if code != ExitOK || decodeMap(t, out)["enabled"] != true {
		t.Fatalf("unattended enable failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "unattended", "run")
	if code != ExitOK {
		t.Fatalf("unattended run failed: code=%d stderr=%s", code, errOut)
	}
	runID := decodeMap(t, out)["id"].(string)
	code, out, errOut = env.exec(httpEnv, "", "unattended", "run-detail", runID)
	if code != ExitOK {
		t.Fatalf("unattended run-detail failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "unattended", "disable")
	if code != ExitOK || decodeMap(t, out)["enabled"] != false {
		t.Fatalf("unattended disable failed: code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = env.exec(httpEnv, "", "audit", "list", "--limit", "5")
	if code != ExitOK || int(decodeMap(t, out)["total"].(float64)) == 0 {
		t.Fatalf("audit list failed: code=%d out=%s err=%s", code, out, errOut)
	}

	// Check-update on URL module & raw API escape hatch
	code, out, errOut = env.exec(httpEnv, "", "module", "check-update", remoteModID)
	if code != ExitOK {
		t.Fatalf("module check-update failed: code=%d stderr=%s", code, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "api", "GET", "/api/v1/modules", "-q", "limit=2")
	if code != ExitOK {
		t.Fatalf("api GET failed: code=%d stderr=%s", code, errOut)
	}
}

func TestDirectModeAndScopeEnforcement(t *testing.T) {
	env := newCLITestEnv(t)
	directEnv := map[string]string{
		"MODORA_DB":         env.dbPath,
		"MODORA_KEY_FILE":   env.keyFile,
		"MODORA_PUBLIC_URL": "https://modora.example.test",
	}

	// 1. Direct mode without token can bootstrap a new API token locally
	code, out, errOut := env.exec(directEnv, "", "--direct", "--actor", "ops-ai", "token", "create", "--name", "bootstrapped", "--scopes", "read,write_draft")
	if code != ExitOK {
		t.Fatalf("direct token bootstrap failed: code=%d stderr=%s", code, errOut)
	}
	created := decodeMap(t, out)
	bootSecret := created["oneTimeSecret"].(string)
	if !strings.HasPrefix(bootSecret, "mod_tok_") {
		t.Fatalf("expected mod_tok_ secret, got %q", bootSecret)
	}

	// 2. Direct mode status works
	code, out, errOut = env.exec(directEnv, "", "status", "--direct")
	if code != ExitOK {
		t.Fatalf("direct status failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["mode"] != "direct" {
		t.Fatalf("expected direct mode, got %s", out)
	}

	// 3. Direct mode WITH read-only token MUST enforce scopes
	scopedEnv := map[string]string{
		"MODORA_DB":        env.dbPath,
		"MODORA_KEY_FILE":  env.keyFile,
		"MODORA_API_TOKEN": env.readToken,
	}
	code, out, errOut = env.exec(scopedEnv, "", "--direct", "module", "list")
	if code != ExitOK {
		t.Fatalf("direct read-only module list should succeed: code=%d stderr=%s", code, errOut)
	}
	code, _, errOut = env.exec(scopedEnv, "", "--direct", "module", "import", "--text", sampleModuleA)
	if code != ExitAuth {
		t.Fatalf("expected ExitAuth (%d) for write with read-only token, got %d (stderr=%s)", ExitAuth, code, errOut)
	}
	errObj := decodeMap(t, errOut)["error"].(map[string]any)
	if errObj["code"] != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN, got %v", errObj)
	}

	// 4. Direct mode WITH draft token can create module + subscription + preview, but CANNOT publish
	draftEnv := map[string]string{
		"MODORA_DB":        env.dbPath,
		"MODORA_KEY_FILE":  env.keyFile,
		"MODORA_API_TOKEN": env.draftToken,
	}
	code, out, errOut = env.exec(draftEnv, "", "--direct", "module", "import", "--text", sampleModuleA, "--alias", "DirectMod")
	if code != ExitOK {
		t.Fatalf("direct import failed: code=%d stderr=%s", code, errOut)
	}
	modID := decodeMap(t, out)["id"].(string)

	code, out, errOut = env.exec(draftEnv, "", "--direct", "sub", "create", "--name", "Direct Sub", "--slug", "direct-sub")
	if code != ExitOK {
		t.Fatalf("direct sub create failed: code=%d stderr=%s", code, errOut)
	}
	subID := decodeMap(t, out)["subscription"].(map[string]any)["id"].(string)

	code, _, errOut = env.exec(draftEnv, "", "--direct", "sub", "add-member", subID, modID)
	if code != ExitOK {
		t.Fatalf("direct add-member failed: code=%d stderr=%s", code, errOut)
	}

	code, _, errOut = env.exec(draftEnv, "", "--direct", "sub", "publish", subID, "--from-preview")
	if code != ExitAuth {
		t.Fatalf("expected ExitAuth (%d) for publish without publish scope, got %d (stderr=%s)", ExitAuth, code, errOut)
	}

	// 5. Direct mode with full token CAN publish
	code, out, errOut = env.exec(directEnv, "", "--direct", "--token", env.fullToken, "sub", "publish", subID, "--from-preview")
	if code != ExitOK {
		t.Fatalf("direct publish with full token failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["release"] == nil {
		t.Fatalf("expected release record, got %s", out)
	}
}

func TestCLIErrorCodesAndDiscovery(t *testing.T) {
	env := newCLITestEnv(t)

	// Missing API token in HTTP mode -> ExitAuth
	code, _, errOut := env.exec(map[string]string{"MODORA_URL": env.server.URL}, "", "module", "list")
	if code != ExitAuth {
		t.Fatalf("expected ExitAuth (%d), got %d stderr=%s", ExitAuth, code, errOut)
	}

	// Not found -> ExitNotFound
	httpEnv := map[string]string{"MODORA_URL": env.server.URL, "MODORA_API_TOKEN": env.fullToken}
	code, _, errOut = env.exec(httpEnv, "", "module", "get", "mod_does_not_exist")
	if code != ExitNotFound {
		t.Fatalf("expected ExitNotFound (%d), got %d stderr=%s", ExitNotFound, code, errOut)
	}

	// Unknown command -> ExitUsage
	code, _, errOut = env.exec(httpEnv, "", "nonexistent-cmd")
	if code != ExitUsage {
		t.Fatalf("expected ExitUsage (%d), got %d stderr=%s", ExitUsage, code, errOut)
	}

	// Mutually exclusive --direct and --url -> ExitUsage
	code, _, errOut = env.exec(nil, "", "--direct", "--url", env.server.URL, "status")
	if code != ExitUsage {
		t.Fatalf("expected ExitUsage (%d), got %d stderr=%s", ExitUsage, code, errOut)
	}

	// Schema self-discovery (full + filtered)
	code, out, errOut := env.exec(nil, "", "schema")
	if code != ExitOK {
		t.Fatalf("schema failed: code=%d stderr=%s", code, errOut)
	}
	schema := decodeMap(t, out)
	if schema["name"] != "modora" || len(schema["resources"].([]any)) < 6 {
		t.Fatalf("unexpected schema: %s", out)
	}

	code, out, errOut = env.exec(nil, "", "schema", "sub")
	if code != ExitOK {
		t.Fatalf("schema sub failed: code=%d stderr=%s", code, errOut)
	}
	if decodeMap(t, out)["name"] != "subscription" {
		t.Fatalf("expected subscription schema, got %s", out)
	}

	// Help text
	code, out, errOut = env.exec(nil, "", "help", "module")
	if code != ExitOK || !strings.Contains(out, "modora module") {
		t.Fatalf("help module failed: code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestCLIAdvancedCases(t *testing.T) {
	env := newCLITestEnv(t)
	httpEnv := map[string]string{
		"MODORA_URL":       env.server.URL,
		"MODORA_API_TOKEN": env.fullToken,
	}

	// Module with MITM hostname + external script to test scripts lock/unlock and risk confirmation
	scriptMod := `#!name=Scripted Module
#!desc=Uses an external script

[Script]
demo = type=http-response,pattern=^https://api\.example\.test/,script-path=https://scripts.example.test/demo.js

[MITM]
hostname = %APPEND% api.example.test
`
	env.fetcher.bodies["https://scripts.example.test/demo.js"] = "console.log('ok');\n"

	// Import from file
	modFile := filepath.Join(env.dir, "scripted.sgmodule")
	if err := os.WriteFile(modFile, []byte(scriptMod), 0o600); err != nil {
		t.Fatalf("write module file: %v", err)
	}
	code, out, errOut := env.exec(httpEnv, "", "module", "import", "--file", modFile, "--alias", "Scripted")
	if code != ExitOK {
		t.Fatalf("import file failed: code=%d stderr=%s", code, errOut)
	}
	modID := decodeMap(t, out)["id"].(string)

	// Toggle module disable/enable
	code, out, errOut = env.exec(httpEnv, "", "module", "update", modID, "--disable")
	if code != ExitOK || decodeMap(t, out)["enabled"] != false {
		t.Fatalf("module disable failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "module", "update", modID, "--enable")
	if code != ExitOK || decodeMap(t, out)["enabled"] != true {
		t.Fatalf("module enable failed: code=%d out=%s err=%s", code, out, errOut)
	}

	// Batch URL import + upstream candidate check/accept
	code, out, errOut = env.exec(httpEnv, "", "module", "import",
		"--source-url", "https://modules.example.test/a.sgmodule",
		"--source-url", "https://modules.example.test/b.sgmodule",
	)
	if code != ExitOK {
		t.Fatalf("batch url import failed: code=%d stderr=%s", code, errOut)
	}
	batchRes := decodeMap(t, out)
	if int(batchRes["succeeded"].(float64)) != 2 {
		t.Fatalf("expected 2 succeeded batch imports, got %s", out)
	}
	urlModID := batchRes["results"].([]any)[0].(map[string]any)["instanceId"].(string)

	// Update upstream body and run check-updates -> accept-update
	env.fetcher.bodies["https://modules.example.test/a.sgmodule"] = sampleModuleA + "DOMAIN,new.example.com,REJECT\n"
	code, out, errOut = env.exec(httpEnv, "", "module", "check-updates")
	if code != ExitOK || int(decodeMap(t, out)["withUpdates"].(float64)) < 1 {
		t.Fatalf("check-updates failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "module", "accept-update", urlModID)
	if code != ExitOK {
		t.Fatalf("accept-update failed: code=%d stderr=%s", code, errOut)
	}

	// Subscription with stale If-Match -> ExitConflict
	code, out, errOut = env.exec(httpEnv, "", "sub", "create", "--name", "Scripted Sub", "--slug", "scripted-sub")
	if code != ExitOK {
		t.Fatalf("sub create failed: code=%d stderr=%s", code, errOut)
	}
	sub := decodeMap(t, out)["subscription"].(map[string]any)
	subID := sub["id"].(string)

	code, _, errOut = env.exec(httpEnv, "", "sub", "set-members", subID, "--if-match", "999", "--json", `[]`)
	if code != ExitConflict {
		t.Fatalf("expected ExitConflict (%d) for stale If-Match, got %d stderr=%s", ExitConflict, code, errOut)
	}

	// Set members properly with current revision
	code, out, errOut = env.exec(httpEnv, "", "sub", "add-member", subID, modID)
	if code != ExitOK {
		t.Fatalf("add-member failed: code=%d stderr=%s", code, errOut)
	}

	// Scripts list, lock --all, unlock
	code, out, errOut = env.exec(httpEnv, "", "sub", "scripts", subID)
	if code != ExitOK || int(decodeMap(t, out)["total"].(float64)) != 1 {
		t.Fatalf("sub scripts failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "lock-script", subID, "--all")
	if code != ExitOK || int(decodeMap(t, out)["total"].(float64)) != 1 {
		t.Fatalf("sub lock-script --all failed: code=%d out=%s err=%s", code, out, errOut)
	}
	lockID := decodeMap(t, out)["items"].([]any)[0].(map[string]any)["id"].(string)
	code, _, errOut = env.exec(httpEnv, "", "sub", "unlock-script", subID, lockID)
	if code != ExitOK {
		t.Fatalf("sub unlock-script failed: code=%d stderr=%s", code, errOut)
	}

	// Publish --from-preview should succeed with --confirm-all-risks (and fail if risks unconfirmed)
	code, out, errOut = env.exec(httpEnv, "", "sub", "preview", subID, "--summary")
	if code != ExitOK {
		t.Fatalf("sub preview failed: code=%d stderr=%s", code, errOut)
	}
	if len(decodeMap(t, out)["risks"].([]any)) > 0 {
		code, _, errOut = env.exec(httpEnv, "", "sub", "publish", subID, "--from-preview")
		if code != ExitConflict {
			t.Fatalf("expected ExitConflict for unconfirmed risks, got %d stderr=%s", code, errOut)
		}
	}
	code, _, errOut = env.exec(httpEnv, "", "sub", "publish", subID, "--from-preview", "--confirm-all-risks")
	if code != ExitOK {
		t.Fatalf("sub publish --confirm-all-risks failed: code=%d stderr=%s", code, errOut)
	}

	// Rotate token & update subscription
	code, out, errOut = env.exec(httpEnv, "", "sub", "rotate-token", subID)
	if code != ExitOK || decodeMap(t, out)["oneTimeDownloadUrl"] == "" {
		t.Fatalf("sub rotate-token failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = env.exec(httpEnv, "", "sub", "update", subID, "--name", "Renamed Sub", "--auto-publish", "safe")
	if code != ExitOK || decodeMap(t, out)["name"] != "Renamed Sub" {
		t.Fatalf("sub update failed: code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestCLIHardeningRegressions(t *testing.T) {
	env := newCLITestEnv(t)
	httpEnv := map[string]string{
		"MODORA_URL":       env.server.URL,
		"MODORA_API_TOKEN": env.fullToken,
	}

	// --auto-publish paused accepted, off rejected.
	code, out, errOut := env.exec(httpEnv, "", "sub", "create", "--name", "Paused Sub", "--slug", "paused-sub", "--auto-publish", "paused")
	if code != ExitOK {
		t.Fatalf("sub create --auto-publish paused failed: code=%d stderr=%s", code, errOut)
	}
	subID := decodeMap(t, out)["subscription"].(map[string]any)["id"].(string)

	if code, _, errOut := env.exec(httpEnv, "", "sub", "create", "--name", "Bad Sub", "--slug", "bad-sub", "--auto-publish", "off"); code != ExitUsage {
		t.Fatalf("expected ExitUsage for --auto-publish off, got code=%d stderr=%s", code, errOut)
	}

	// --direct without --key-file rejected.
	if code, _, errOut := env.exec(map[string]string{"MODORA_DB": env.dbPath}, "", "module", "list", "--direct"); code == ExitOK {
		t.Fatalf("expected error for --direct without --key-file, got stderr=%s", errOut)
	}

	// modora health exits non-zero when server is not ready (no store configured -> /readyz returns 503).
	unhealthySrv := httptest.NewServer(httpapi.NewRouter(httpapi.Options{
		Build: config.BuildInfo{Version: "test"},
	}))
	defer unhealthySrv.Close()
	if code, out, errOut := env.exec(map[string]string{"MODORA_URL": unhealthySrv.URL}, "", "health"); code == ExitOK {
		t.Fatalf("expected non-zero exit for unhealthy modora health, got out=%s err=%s", out, errOut)
	}

	// pin-release requires publish scope (draftToken lacks publish).
	draftEnv := map[string]string{
		"MODORA_URL":       env.server.URL,
		"MODORA_API_TOKEN": env.draftToken,
	}
	if code, _, errOut := env.exec(draftEnv, "", "sub", "pin-release", subID, "rel_missing"); code != ExitAuth {
		t.Fatalf("expected ExitAuth (%d) for pin-release with write_draft token, got code=%d stderr=%s", ExitAuth, code, errOut)
	}

	// --value "--help" must not be stolen as global --help.
	code, out, errOut = env.exec(httpEnv, "", "sub", "add-override", subID, "--section", "Rule", "--action", "append", "--value", "--help")
	if code != ExitOK || strings.Contains(out, "\"usage\"") {
		t.Fatalf("expected --value '--help' to be treated as flag value, got code=%d out=%s err=%s", code, out, errOut)
	}
}
