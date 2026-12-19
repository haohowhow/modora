# Modora

**Self-hosted Surge `.sgmodule` aggregation, compilation, and atomic release platform.**

Install one fixed HTTPS subscription URL on your iPhone/Mac/Apple TV once. Manage upstream modules, per-instance and per-device parameters, local overrides, script version locking, preview diffs, conflict diagnostics, rollback, unattended risk-gated updates, notifications, and MCP Agent automation from a single Go + Vue 3 binary.

## Features

- **Deterministic Surge Compiler (`internal/surge`)**: Pure, I/O-free parser/compiler with BOM/CRLF normalization, quote/brace-aware `#!arguments`, single-pass `{{{arg}}}` substitution, `#!system` & recursive-descent `#!requirement` evaluation, `[General]`, `[Rule]` (incl. `RULE-SET`/`DOMAIN-SET`), `[URL Rewrite]`, `[Header Rewrite]`, `[Body Rewrite]`, `[Map Local]`, `[Host]`, `[Script]`, `[MITM]`, `[Panel]`, and `[SSID Setting]`, plus `FORBIDDEN_SECTION`, `UNSUPPORTED_SECTION`, conflict diagnostics with source-line locations, and `MATCH_OVERLAP`/`DUPLICATE_SCRIPT_EXECUTION` warnings.
- **Security & Encryption at Rest**: AES-256-GCM encryption for URLs, raw modules, argument values, overrides, previews, releases, locked scripts, and notification configs; DB master-key canary check at startup and `/readyz`; bcrypt admin login with sliding-window rate limiting; HttpOnly session cookies + session-bound CSRF token (`modora_csrf` + `X-CSRF-Token`); scoped Bearer API tokens (`read`, `write_draft`, `publish`, `rollback`); SSRF-protected HTTPS fetcher (public-IP pinning, port 443 only, redirect stripping, HTML sniffing, 2 MiB limit); automatic `/sub/<token>/` and `/sub-asset/<token>/` log redaction.
- **Atomic Releases & Rollback**: Immutable previews with expiry, input/artifact digest verification, risk confirmation checklists, idempotent atomic publishing, release retention preserving active/pinned/rollback-referenced versions, and instant rollback that pauses auto-publish while preserving your draft.
- **Unattended Mode**: Background scheduler with exponential retry backoff, risk assessment (`NEW_SCRIPT`, `NEW_CRON`, `EXPAND_MITM`, `DISABLE_CERT_VERIFY`, `PARAM_MIGRATION`, `EMPTY_MODULE`), manual-draft protection (`MANUAL_DRAFT_PENDING`), and per-target decision logs.
- **Multi-Device Parameters & Local Overrides (M6)**: Per-subscription platform (`ios` / `macos` / `tvos`), parameter comparison matrix, explicit empty-string overrides, post-merge `append` / `replace` / `remove` local overrides (exact, contains, regex) with preview hit counts.
- **Script Version Locking (M6)**: Fetch and encrypt immutable snapshots of external HTTPS scripts, rewrite `script-path` to HMAC-authenticated `/sub-asset/<token>/<sha256>.js` endpoints with ETag/304 caching, and keep historical snapshots available for rollback.
- **MCP Server (M6)**: Standard JSON-RPC 2.0 MCP server over both `POST /api/v1/mcp` and `modora mcp` stdio transport, reusing the same release service with strict per-tool scope enforcement.
- **Notifications (M6)**: Encrypted Bark and HTTPS Webhook notifications with SSRF protection, masked UI display, test delivery, and hooks for candidate detection, publish, auto-publish, auto-pause, and rollback.

## Quick Start

### Local Development

```bash
make bootstrap
MODORA_ADMIN_PASSWORD='change-me-123' go run ./cmd/modora admin init
make dev
```

Open `http://127.0.0.1:5173`. `make dev` automatically creates a persistent local key at `data/dev.key` if `MODORA_KEY_FILE` is not set.

### Single-Binary Build

```bash
make check
make test
make build
./bin/modora serve
```

### Docker Compose Deployment

See [`deploy/README.md`](deploy/README.md) and [`DEVELOPMENT.md`](DEVELOPMENT.md) Section 10. Reverse proxy templates are in `deploy/caddy.Caddyfile.example` and `deploy/nginx.conf.example`.

## CLI Reference

| Command | Description |
|---|---|
| `modora serve` | Run HTTP server, embedded Web UI, and unattended scheduler |
| `modora migrate` | Apply pending SQLite migrations |
| `modora admin init` | Initialize administrator password (interactive prompt or `MODORA_ADMIN_PASSWORD`) |
| `modora backup <path> [--encrypt]` | Create online SQLite `VACUUM INTO` backup (`0600`) |
| `modora restore <path> [--decrypt] [--force]` | Validate and atomically restore a backup |
| `modora verify` | Print JSON integrity, migration, and key canary verification report |
| `modora mcp` | Run stdio JSON-RPC 2.0 MCP server (requires `MODORA_API_TOKEN`) |
| `modora version` | Print embedded version, commit, and build time |

## Documentation

- [`DEVELOPMENT.md`](DEVELOPMENT.md) — Architecture, contracts, deployment, and iPhone real-device checklist
- [`docs/openapi.yaml`](docs/openapi.yaml) — OpenAPI 3.1 REST specification
- [`docs/progress.md`](docs/progress.md) — Milestone verification log
- [`deploy/README.md`](deploy/README.md) — Operations, reverse proxy, backup/restore, and MCP guide
