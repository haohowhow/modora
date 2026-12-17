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
- **Unverified / Deferred Items**:
  - Docker image build (`make image`) and `go test -race ./...` (requires Docker daemon / C toolchain for race detector).
  - iPhone Surge real-device verification (scheduled for M5).

## Next Milestone: M1 — Offline Surge Compiler

- Implement parser, `#!arguments` substitution, section merger, diagnostics, and deterministic serializer in `internal/surge`.
- Pass Section 5.3 golden byte-for-byte test (`testdata/golden/daily.sgmodule`) plus the three regression tests and `FuzzParse`.
