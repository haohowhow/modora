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

## Next Milestone: M1 — Offline Surge Compiler

- Implement parser, `#!arguments` substitution, section merger, diagnostics, and deterministic serializer in `internal/surge`.
- Pass Section 5.3 golden byte-for-byte test (`testdata/golden/daily.sgmodule`) plus the three regression tests and `FuzzParse`.
