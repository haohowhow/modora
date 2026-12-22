# Modora Progress Log

## M0 — Project Foundation & Skeleton (Completed)

- **Repository & Toolchain**:
  - Initialized Git repository (`main`) and Go module (`modora.local/server`).
  - Locked toolchain versions: Go `1.27.5` (`go.mod`), Node `24.18.0` (`.node-version`), pnpm `12.29.0` (`web/package.json`).
  - Added `.editorconfig`, `.gitattributes`, `.gitignore`, `.dockerignore`, `.env.example`, `Makefile`, `Dockerfile`, `compose.yaml`, and `.github/workflows/ci.yml`.
- **Backend Skeleton (`cmd/modora`, `internal/*`, `migrations`)**:
  - `internal/config`: `MODORA_*` env loading, validation, and `-ldflags` build metadata.
  - `internal/store` & `migrations/0001_init.sql`: SQLite (`modernc.org/sqlite`) with foreign keys, WAL, busy timeout, and idempotent schema migrations covering Section 4 tables.
  - `internal/httpapi`: Gin router with `X-Request-ID`, `/healthz`, `/readyz`, `/api/v1/meta`, structured JSON errors, and embedded SPA fallback.
  - `internal/webui`: dual build tags (`!embed_webui` for dev/Go tests, `embed_webui` for production single-binary builds).
  - Package boundaries stubbed for M1–M5: `internal/surge` (pure, no DB/net), `internal/fetch`, `internal/jobs`, `internal/release`, `internal/auth`.
  - Section 5.3 golden fixtures created in `testdata/inputs/{a,b}.sgmodule` and `testdata/golden/daily.sgmodule`.
- **Frontend Skeleton (`web/`)**:
  - Vue 3 + TypeScript + Vite + Naive UI + Vitest.
  - `vite.config.ts` bound to `127.0.0.1:5173` proxying `/api`, `/sub`, `/healthz`, `/readyz` to `127.0.0.1:8765`.
  - Initial shell reads `/api/v1/meta` and renders backend version & schema status.
- **Container Verification**:
  - Rootless Docker Engine `29.10.2` + Docker Compose `v5.8.1` installed under user space with `uidmap` subordinate UID/GID mapping, running as `systemd --user` service (`docker.service`) with linger enabled.
  - `make image` succeeded (`modora:2c27363`).
  - Container smoke test passed: `/healthz` 200, `/readyz` 200 (db ok, migrations `0001_init.sql`, key valid), `/api/v1/meta` reports embedded web UI, `/` serves `<title>Modora</title>`.
  - `compose.yaml` validated with `docker compose config --quiet`.
- **Unverified / Deferred Items**:
  - iPhone Surge real-device verification (scheduled for M5).
  - `go test -race ./...` (no local C compiler; CI runs it).

## Interactive Frontend Prototype (Pre-M4 UI Shell)

- **Scope & Architecture (`web/src/`)**:
  - Built a fully clickable Vue 3 + TypeScript + Naive UI management console prototype (`OverviewView`, `ModulesView`, `ModuleDetailView`, `SubscriptionsView` with `Members`/`Publish`/`Releases` tabs, `SystemView`, and `LoginView` preview) with responsive desktop/mobile layouts and Light/Dark themes.
  - Added a decoupled `ModoraApi` service layer (`web/src/api/service.ts`) backed by a stateful `localStorage`-persisted `MockService` (`web/src/api/mockService.ts`), a live `/api/v1/meta` probe (`web/src/api/client.ts`), and a typed `HttpService` REST adapter stub (`web/src/api/httpService.ts`) ready for M2/M3 backend wiring (`VITE_API_MODE=http`).
  - Implemented deterministic client-side `.sgmodule` preview compilation, single-pass `{{{arg}}}` rendering, unified diff, and source-line diagnostics (`web/src/api/previewCompiler.ts`) matching `testdata/golden/daily.sgmodule` byte-for-byte.
- **Unverified / Remaining Backend Work**:
  - Backend M1 (`internal/surge` Go compiler), M2 (persistent sources/fetcher), M3 (auth, REST endpoints, release & `/sub` delivery), and M4 real-API integration remain to be implemented.

## Unattended Mode — Initial Backend Implementation

- **Scope**: Persisted unattended-mode switch, scheduled/manual cycle bookkeeping, per-target decision/audit persistence, pure risk assessment for auto-publish gating, and HTTP API. Actual source refresh and safe auto-publish runners remain to be wired once M1–M3 land.
- **Migration (`migrations/0002_unattended.sql`)**: Added singleton `unattended_mode`, `unattended_runs`, and `unattended_decisions` tables with indexes.
- **Config**: Added `MODORA_UNATTENDED` (default `false`; seeds the mode row on first startup) and documented it in `.env.example`.
- **Packages**:
  - `internal/unattended/types.go`: mode, run, decision, status, and risk types.
  - `internal/unattended/policy.go`: deterministic, I/O-free change risk assessment (`NEW_SCRIPT`, `NEW_CRON`, `EXPAND_MITM`, `DISABLE_CERT_VERIFY`, `PARAM_MIGRATION`, `EMPTY_MODULE`) with BOM/CRLF normalization.
  - `internal/unattended/repo.go`: SQLite persistence with stale-running-run reconciliation and audit-event writes.
  - `internal/unattended/service.go`: mode toggle, concurrency guard, panic-safe runner orchestration, and run finalization.
  - `internal/jobs/scheduler.go`: periodic non-overlapping tick scheduler, error callback, and bounded-concurrency `RunConcurrent` helper.
  - `internal/httpapi/server.go`: `GET/PUT /api/v1/unattended`, `GET/POST /api/v1/unattended/runs`, `GET /api/v1/unattended/runs/{id}` with strict JSON validation and stable error codes.
  - `cmd/modora/main.go`: initializes mode state, reconciles interrupted runs on startup, runs the scheduler with graceful shutdown, and wires the service into HTTP.
- **Tests**: Added unit/integration tests for policy risks, repository persistence, service lifecycle/concurrency/panic handling, scheduler behavior, config validation, and unattended HTTP workflow. `go test ./...` and `go vet ./...` pass.
- **Unverified / Deferred**:
  - `go test -race ./...` could not run locally because cgo/C compiler is unavailable (CI runs it).
  - No concrete source-refresh or auto-publish runner is registered yet; those depend on M1 compiler, M2 fetcher/persistence, and M3 release service. Unattended cycles currently record a completed run with zero decisions.
  - Endpoints are unauthenticated until M3 auth/session and scoped API tokens are implemented; actor is recorded as `local`/`unattended`.
  - Frontend has not been wired to these endpoints.

## Backend Prototype — M1/M2/M3 + Unattended Runners (Implemented)

- **Compiler (`internal/surge`)**:
  - Implemented deterministic parser/compiler for metadata (`#!name`, `#!desc`, `#!arguments*`, `#!system`, `#!requirement`), single-pass `{{{arg}}}` rendering, precedence (argument map/overrides > instance custom > default), BOM/CRLF normalization, and supported sections (`General`, `Rule`, `URL Rewrite`, `Header Rewrite`, `Body Rewrite`, `Map Local`, `Host`, `Script`, `MITM`) with diagnostics for undeclared/missing args, invalid values/declarations, forbidden sections/fields, conflicts, and unknown policies.
  - Passes the Section 5.3 golden fixture byte-for-byte plus swap-order, remove-module, undeclared-placeholder, metadata, merge-conflict, and forbidden-section regression tests.
- **Crypto & Fetch**:
  - Added `internal/secret` AES-256-GCM box with key-file loading and ephemeral dev key fallback.
  - Implemented `internal/fetch` HTTPS fetcher with SSRF defenses (HTTPS-only, port 443, public-IP resolution validation, IP-pinned dialing, redirect limit, conditional ETag/Last-Modified requests, HTML/content-type rejection, 2 MiB decompressed limit, UTF-8 validation).
- **Persistence (`migrations/0003_core.sql`)**:
  - Added `admin_users`, `admin_sessions`, `settings`, `idempotency_keys`; extended `sources` (label/candidate), `instances` (sensitive args), `subscriptions` (last upstream/publish/download timestamps), `previews` (change summary/risks/blocked/unchanged flags), `audit_events` (target label), and `tokens` (name).
  - All sensitive source URLs, raw source versions, argument values, member overrides, preview artifacts, release artifacts, and input snapshots are encrypted at rest.
- **Auth (`internal/auth`)**:
  - Implemented bcrypt admin initialization (`modora admin init`), login/logout sessions (HttpOnly cookie, SHA-256 token hashes), scoped API tokens (`read`, `write_draft`, `publish`, `rollback`) with masking, expiry, revocation, and last-used tracking.
  - `httpapi` enforces session or Bearer token authentication on `/api/v1/*` (meta/sessions public), checks API token scopes, and rejects cross-origin unsafe cookie requests. Cookie CSRF tokens are not yet implemented (same-site cookie + Origin check only).
- **Release Service (`internal/release`)**:
  - Module/source persistence: text/file/URL import, batch URL import with per-line results, duplicate instance, update alias/enabled, archive guard (409 with subscription details), argument views/patch, upstream candidate checking/accept/dismiss, and audit recording.
  - Subscription persistence: create/update/list/get, token rotation, member ordering with `If-Match` draft revision checks, preview compilation with diagnostics/diff/risks/change summary, idempotent atomic release publish with preview freshness/expiry/risk confirmation/duplicate skip, release list/pin, rollback pausing auto-publish, and `/sub/{token}/{slug}.sgmodule` download with auth-before-ETag, 304, strong ETag, and private cache headers.
  - Unattended runners wired: `source-refresh` checks URL sources, auto-promotes risk-free candidates and leaves risky candidates for review; `auto-publish` compiles `safe` subscriptions, pauses auto-publish on detected risks, and publishes safe changes with audit/decisions.
- **HTTP API (`internal/httpapi`)**:
  - Implemented all endpoints used by `web/src/api/httpService.ts` with camelCase JSON DTOs matching frontend domain types, strict JSON decoding, structured errors/details, request IDs, and scoped bearer auth.
  - Updated `docs/openapi.yaml` for sessions, modules, subscriptions, previews, releases, rollback, policies, tokens, audit events, downloads, and unattended endpoints.
- **Tests**: Added/updated tests across secret, fetch, auth, release (end-to-end preview/publish/download/rollback, stale/blocked/archive guard, URL candidate flow, unattended runners), compiler, scheduler, config, and HTTP API workflows. `gofmt`, `go vet ./...`, and `go test ./...` pass locally.

- **Backend Refinements (`migrations/0004_backend_refinements.sql`)**:
  - Added `subscriptions.manual_draft` tracking: manual argument/member/module edits and user-accepted candidates mark the draft as manual; `auto-publish` pauses the subscription with `MANUAL_DRAFT_PENDING` instead of publishing user drafts; publish/duplicate-skip clears the marker.
  - Added source retry backoff state (`consecutive_failures`, `next_check_at`, `last_error`): transient failures back off exponentially (5m/10m/20m then normal interval), source refresh skips sources until due, and successful checks reset the state.
  - Enforced member override validation (declared argument names only, reject newline/NUL values) and release retention pruning (`RetainReleases`, preserving active, pinned, and rollback-referenced releases).
  - Added regression tests for overrides, retention, source backoff, manual-draft auto-pause, and `FuzzParse`.

- **Backend Hardening & Completion (`internal/*`, `cmd/modora`)**:
  - **Request-ID audit propagation (`internal/auditctx`)**: Added context propagation from `X-Request-ID` middleware into `auth`, `release`, and `unattended` audit event inserts (including `target_label` in unattended audits).
  - **Compiler completeness (`internal/surge`)**: Added quote/brace-aware `#!arguments` parsing (blocking malformed/empty segments), whitelisted `#!system` (`ios`/`macos`/`tvos`) and recursive-descent `#!requirement` (`CORE_VERSION`/`SYSTEM`, `&&`/`||`/`!`/parens/comparisons), post-render structural injection guard (`RENDER_STRUCTURE_INVALID`), parenthesis-aware rule policy extraction (`POLICY_LIST_UNVERIFIED` info when allowlist empty), `MATCH_OVERLAP` and `DUPLICATE_SCRIPT_EXECUTION` warnings, relative `script-path`/`data-file` HTTPS resolution (`RELATIVE_PATH_UNRESOLVED` when missing base), strict MITM key allowlist and `%APPEND%`/`%INSERT%`/override merge rules, `DISABLE_CERT_VERIFY` risk detection, case-insensitive Host/General conflict checks, `SourceMap` line mapping, residual placeholder check (`RESIDUAL_PLACEHOLDER`), and 2 MiB output cap (`OUTPUT_TOO_LARGE`).
  - **Security & Auth (`internal/secret`, `internal/store`, `internal/auth`, `internal/httpapi`, `cmd/modora`)**: Added `KeyVersion()` and DB master-key canary verification (`VerifyKeyCanary`/`VerifyOrInitKeyCanary`, enforced at startup and `/readyz` 503 check), session-bound CSRF token (`modora_csrf` + `X-CSRF-Token`, Origin/`Sec-Fetch-Site`/Referer checks, Bearer token bypass, wired into `web/src/api/httpService.ts`), sliding-window login failure rate limiter (`429 RATE_LIMITED` + `Retry-After` + audit), token-redacting `slog` access logs and quiet custom panic recovery (`io.Discard` writer), and Linux no-echo interactive password confirmation for `admin init`.
  - **Fetcher hardening (`internal/fetch`)**: Fixed timeout classification (`UPSTREAM_TIMEOUT`), stripped credential/conditional headers across redirects, rejected unexpected 304 responses without conditional headers, added HTML body sniffing, and added package-private DNS lookup hook for private/mixed IP SSRF tests.
  - **Release service & API (`internal/release`, `internal/httpapi`)**: Marked `manual_draft = 1` on `UpdateSubscriptionMembers`, persisted `ETag`/`Last-Modified` on `ImportURL`, passed masked `SourceURL` into `surge.ModuleInput`, surfaced `DISABLE_CERT_VERIFY` risk and restricted `auto-publish` risk auto-confirmation to pre-existing non-empty sensitive args, masked sensitive argument values (`••••••••`) in `GET /api/v1/modules/:id/arguments`, moved `CreatePreview` reads to a read-only tx and `PublishRelease`/`RollbackSubscription` checks/writes/idempotency into single atomic transactions using `dbQueryer`, added bounded concurrency (`fetch.DefaultConcurrency`) to `BatchImportURLs`/`CheckAllUpdates`/`sourceRefreshRunner` (with resilient `failed` counts in `check-all`), and added query search/filtering/pagination with `X-Total-Count` on modules, subscriptions, releases, and audit events.
  - **Backup, restore & verify CLI (`internal/store/backup.go`, `cmd/modora/main.go`)**: Added online `VACUUM INTO ?` backups (0600, integrity-checked, optional `--encrypt`), validated atomic restores (`--decrypt`, `--force`, canary check, stale WAL/SHM cleanup), and `modora verify` JSON report.
  - **Docs**: Updated `docs/openapi.yaml` for CSRF, rate limiting, `check-all.failed`, sensitive argument masking, and list query parameters / `X-Total-Count`.

### Unverified / Deferred
- `go test -race ./...` not run locally (no cgo/C compiler); CI runs it.
- Real iPhone Surge device acceptance, live remote upstream checks, TLS/DNS edge cases, and production reverse-proxy/TLS deployment remain unverified.
- MCP tools, notifications, and script version locking remain M6.
- Frontend has not yet been switched to `VITE_API_MODE=http` and manually smoke-tested against this backend; device acceptance is next.

## M4/M5/M6 Completion — Release Ready (`v0.1.0` candidate, pending iPhone device acceptance)

- **Schema & Security (`migrations/0005_m6_features.sql`, `internal/secret`, `internal/fetch`, `internal/httpapi`)**:
  - Added `migrations/0005_m6_features.sql`: `subscriptions.encrypted_overrides`, `previews.override_hits_json`, `script_snapshots`, and `subscription_script_locks` (+ index).
  - Added domain-separated HMAC-SHA256 capability tokens (`SignToken` / `VerifyToken`) to `internal/secret/box.go` for `/sub-asset/<token>/<sha256>.js` authentication.
  - Exported `fetch.NewSafeTransport` and `resolvePublicIPsWith` so outbound notification delivery shares Modora's public-IP-pinned SSRF defenses.
  - Extended `internal/httpapi/logging.go` (`RedactPath`, `RedactSecrets`) to redact `/sub-asset/<token>/...` alongside `/sub/<token>/...`.
- **Compiler Extensions (`internal/surge`)**:
  - Added `[Panel]` (case-insensitive dedup + `PANEL_CONFLICT`) and `[SSID Setting]` (quoted-SSID parsing + `SSID_SETTING_CONFLICT`) after `[MITM]`, preserving existing golden section order byte-for-byte. Verified `RULE-SET` / `DOMAIN-SET` policy extraction.
  - Added pure local override engine (`append`/`replace`/`remove` with `exact`/`contains`/`regex`, MITM `%APPEND%` merge, safety checks rejecting forbidden sections/MITM cert fields/control chars/`#!`/section headers) returning per-rule `OverrideHits`.
  - Added `LockedScripts` `script-path` rewriting (preserving quotes) and `ExtractScriptRefs`.
- **Notifications (`internal/notify`, `internal/release`)**:
  - Implemented encrypted Bark & HTTPS Webhook settings (`settings.notifications_config_enc`), SSRF-safe delivery, URL masking, masked-sentinel preservation, synchronous test endpoint (`POST /api/v1/notifications/test`), and event hooks for `candidate_detected`, `publish`, `auto_publish`, `auto_pause`, and `rollback`.
- **Release Service (`internal/release`)**:
  - Masked non-empty sensitive values consistently across all API-facing module responses (`GetModule` / `ListModules`) and sensitive member overrides (`hydrateSubscriptionWith`), while compiling plaintext internally and preserving stored encrypted values when receiving the `••••••••` sentinel.
  - Added `tvos` platform support, `ManualDraft` / `BlockingErrorCount` / `Overrides` / `OverrideHits` DTO fields, `inputDigestPayload` coverage of overrides & locked scripts, `UpdateSubscriptionOverrides` (`If-Match`), and script version locking (`ListSubscriptionScripts`, `LockSubscriptionScript`, `LockAllSubscriptionScripts`, `UnlockSubscriptionScript`, `DownloadScriptAsset` preserving snapshots after unlock).
- **MCP Server & CLI (`internal/mcp`, `internal/httpapi`, `cmd/modora`)**:
  - Implemented standard JSON-RPC 2.0 MCP server (`initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`) with 9 tools (`list_modules`, `list_subscriptions`, `get_module_arguments`, `add_module`, `set_module_arguments`, `remove_member`, `preview`, `publish`, `rollback`) enforcing per-tool token scopes (`read`, `write_draft`, `publish`, `rollback`).
  - Exposed `POST /api/v1/mcp` and added `modora mcp` stdio subcommand (authenticating `MODORA_API_TOKEN`, writing only JSON-RPC to stdout).
  - Updated `docs/openapi.yaml` for overrides, script locking, `/sub-asset/{token}/{sha256}.js`, notifications, MCP, `tvos`, `manualDraft`, `blockingErrorCount`, and `overrideHits`.
- **Frontend Console Integration (`web/`)**:
  - Switched `web/src/api/index.ts` default mode to `'http'`; expanded `domain.ts`, `client.ts`, `service.ts`, `httpService.ts`, `mockService.ts`, and `useModoraStore.ts` (including live `/readyz`, unattended mode, overrides, script locking, notifications, and 401 session cleanup).
  - Upgraded `AppShell`, `LoginView`, `OverviewView`, `ImportModuleModal`, `ModulesView`, `ModuleDetailView` (multi-device arg comparison + masked-secret dirty tracking + risk flags), `CreateSubscriptionModal` (`tvos`), `SubscriptionsView` (edit modal + manual-draft pause banner + new tabs), `SubscriptionMembersTab` (inherited values + empty-string button + password masking), `SubscriptionPublishTab` (`info` diagnostics + override hit stats + stale-preview auto-reload), `SubscriptionReleasesTab`, and `SystemView` (unattended panel + run decision modal, notifications panel, MCP setup guide, live `/readyz`).
  - Added `SubscriptionOverridesTab.vue` and `SubscriptionScriptsTab.vue`.
- **E2E, Deployment Templates & Docs**:
  - Added `@playwright/test` (`web/playwright.config.ts`, `web/e2e/modora.spec.ts`), updated `web/package.json` (`"test": "vitest run src"`, `"test:e2e": "playwright test"`), `Makefile` (persistent `data/dev.key` + `make e2e`), `.github/workflows/ci.yml`, `.gitignore`, and `.dockerignore`.
  - Added `README.md`, `deploy/caddy.Caddyfile.example` (preserving upstream `ETag` and `Cache-Control` while redacting `/sub/*` and `/sub-asset/*` logs), `deploy/nginx.conf.example`, and expanded `deploy/README.md`.

### Verification Executed
- `gofmt -w cmd internal migrations && make check` — PASS (`gofmt`, `go vet ./...`, `vue-tsc -b --noEmit`).
- `make test` — PASS (all Go packages including `internal/secret`, `internal/notify`, `internal/surge`, `internal/fetch`, `internal/release`, `internal/mcp`, `internal/httpapi`, plus 4/4 Vitest suites / 17/17 tests).
- `go test -fuzz=FuzzParse -fuzztime=3s ./internal/surge` — PASS (`326339` execs, 0 crashes).
- `make build` — PASS (`CGO_ENABLED=0` single binary `bin/modora` with embedded HTTP-mode web UI).
- `pnpm --dir web test:e2e` (same suite invoked by `make e2e`) — PASS (`2 passed (18.3s)`): Desktop (1280×800) full flow from login through golden publish, `/sub/` 200+ETag+304, log redaction, local override `1 次命中`, 409 archive guard, broken-module line-4 jump, remove & rollback to golden bytes, unattended toggle/run/decisions, encrypted Bark notification, scoped read-only API token + HTTP MCP (`list_modules` OK, `publish` `FORBIDDEN`), live `/readyz`; Mobile (390×844) drawer navigation and cards with overflow `<= 4px`.
- **CLI Backup/Verify/Restore/Wrong-Key/MCP Drill** (isolated temp dir, cleaned up): encrypted `modora backup --encrypt` (`0600`), `modora verify` (`integrity_ok: true`, `key_valid: true`, `0005_m6_features.sql`), `modora restore --decrypt --force` (`instances: 1`, `subscriptions: 1`), wrong-key `modora verify` rejected (non-zero exit), and `modora mcp` stdio returned 3 valid JSON-RPC responses containing `DrillA`.
- **Docker Compose & Container Smoke Drill** (temp volume/keys, cleaned up): `docker compose config --quiet` passed; `make image` built `modora:db8dc85` (`96ae9350adb3`); container `migrate` (`applied=5`, `0005_m6_features.sql`), `admin init`, `serve` passed `/healthz` 200, `/readyz` 200 (`database: ok`, `key.valid: true`), `/api/v1/meta` (`webui_embedded: true`), `/` HTML 200, and wrong-key startup exited non-zero (`master encryption key does not match database`).

### Unverified / Remaining Manual Checks
- `go test -race ./...` was not run locally because no C compiler (`gcc`) is installed in this environment (CI runs it on `ubuntu-latest`).
- Physical iPhone Surge real-device acceptance checklist (`DEVELOPMENT.md` Section 11) remains unchecked and requires testing against a real device, domain, and TLS reverse proxy.
- Live remote upstream module fetches and real Bark/Webhook push deliveries were verified with offline mocks/SSRF tests rather than external production endpoints.

## `v0.1.0` Pre-Release Hardening & Release

- **Root Cause of CI Failure Emails**: GitHub Actions CI (`ci.yml`) had been failing on push since `pnpm` `12.30.1` became default under Corepack against pinned `pnpm@12.29.0` (`ERR_PNPM_BAD_PM_VERSION`). Fixed by running `corepack prepare pnpm@12.29.0 --activate` in `.github/workflows/ci.yml` and running `pnpm` inside `web/` in `Makefile`.
- **Backend Security, Config, Auth, Fetch, Notify & Store**:
  - Stricter `MODORA_PUBLIC_URL` validation (`ValidatePublicURL`), bcrypt 72-byte password cap, API token expiry bounds (`1..3650`), throttled `last_used_at` writes, and rate-limit audit debouncing.
  - Shared `http.Transport` with `*url.Error` secret redaction in `internal/fetch` and `internal/notify`, `UPSTREAM_CANCELED`/body-read timeout classification, and expanded IPv6/NAT64/Teredo/6to4/documentation prefix SSRF blocking.
  - Hardened `httpapi` (`SetTrustedProxies` loopback only, `HEAD` routes, `413 PAYLOAD_TOO_LARGE`, `https://` Origin check, tightened RBAC scopes including `publish` for unattended/notifications/pin/token-rotate/safe auto-publish and all 4 scopes without escalation for `/tokens`, redaction of `//sub/...` paths).
  - Read-only backup verification, active-only token inspection, panic-safe scheduler ticks, macOS hidden password prompt, TTY echo restore on signal, graceful notification drain, and safer restore rename order.
- **Compiler, Release Engine, Migration `0006`, MCP & CLI**:
  - Compiler fixes for escape/quote-aware comma splitting, brace-aware rule fields, Kleene 3-valued `#!requirement` evaluation, `[General]` `%APPEND%`/`%INSERT%` merge, `[MITM]` non-hostname conflict (`MITM_CONFLICT`), `INVALID_SUBSCRIPTION_NAME`, Unicode-safe `Map Local` scanning, post-override `DISABLE_CERT_VERIFY`, and `Header/Body Rewrite` overlap keys.
  - Added `migrations/0006_script_lock_url_encryption.sql` encrypting locked script URLs at rest; eliminated plaintext leaks in `releases.source_versions_json`, `previews.diff_json`, and `idempotency_keys.response_json`; bounded `computeDiff` memory (`<= 8 MB`); fixed concurrent script-snapshot/candidate-accept races and `EventError` notification dispatch; tightened `slugRE` to 2–40 chars and guarded `If-Match` inside transactions.
  - Tightened MCP JSON-RPC validation (`-32600`, omitted `id` notifications, error sanitization, `ServeStdioWithValidator`) and CLI (`--direct` requires `--key-file`, aligned scopes/schema, `paused` policy fix, `health` non-zero exit, flag extraction).
- **Frontend Console, Docker & Docs**:
  - Added auth guards, race guards, masked-secret sentinel handling, clipboard failure toasts, token expiry/audit truncation UI, `TokenRevealModal` `kind` prop, `previewCompiler` `[Panel]`/`[SSID Setting]` and quote/brace argument parsing, Dockerfile `HEALTHCHECK`, Compose env/build args, reverse-proxy templates, and synced all documentation and `docs/openapi.yaml`.
- **Regression Tests & Additional Fixes**:
  - Added focused regression tests across `config`, `auth`, `fetch`, `notify`, `surge`, `unattended`, `release/hardening_test.go`, `httpapi/hardening_test.go`, `httpapi/unattended_test.go`, `mcp`, `cli`, and `web/src/api/previewCompiler.test.ts`.
  - Fixed nested `*url.Error` unwrapping in `internal/fetch/fetcher.go` and `internal/notify/notifier.go`, masked `subscription_script_locks.original_url` with `notify.MaskURL` (keeping the full URL encrypted in `encrypted_url`), tightened `unquoteDefaultValue` for multi-quoted `#!arguments` defaults in Go and TS, and fixed `ModulesView.vue` mobile check-update handler.
- **Verification**:
  - `gofmt -l cmd internal migrations` — PASS (clean).
  - `make check` — PASS (`go vet ./...`, `vue-tsc -b --noEmit`).
  - `make test` — PASS (all 13 Go packages + 4/4 Vitest suites / 18/18 tests).
  - `go test -race -count=1 ./...` (`golang:1.27` Docker) — PASS (0 data races).
  - `go test -fuzz=FuzzParse -fuzztime=5s ./internal/surge` — PASS (`536241` execs, 0 crashes).
  - `make build && go vet -tags embed_webui ./... && go test -tags embed_webui -count=1 ./...` — PASS.
  - `make e2e` — PASS (`2 passed (18.7s)`).
  - Isolated Docker Compose & container smoke test (`0006_script_lock_url_encryption.sql`, `admin init`, `/healthz`, `/readyz`, `HEAD /readyz`, `/api/v1/meta`, `modora health`, `backup --encrypt`, `verify`, `restore --decrypt --force`, `verify` restored DB) — PASS (temp container/image/dir cleaned up).
