# Modora Deployment & Operations Guide

Refer to Sections 8, 10, and 11 of `../DEVELOPMENT.md` for full security and acceptance requirements.

## 1. Quick Production Deployment (Docker Compose)

```bash
umask 077
mkdir -p secrets
if [ ! -e secrets/master.key ]; then openssl rand -hex 32 > secrets/master.key; fi
cp .env.example .env
# Edit .env and set MODORA_VERSION (e.g. 0.1.0) and MODORA_PUBLIC_URL (https://modora.your-domain.com)
docker compose config --quiet
docker compose build
docker compose run --rm modora migrate
docker compose run --rm modora admin init
docker compose up -d
docker compose ps
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

## 2. Reverse Proxy Requirements

Ready-to-adapt templates are provided in this directory:

- `deploy/caddy.Caddyfile.example`
- `deploy/nginx.conf.example`

Key requirements:

- Terminate TLS and forward HTTPS traffic to `127.0.0.1:8765` with `X-Forwarded-Proto: https` (ensures `Secure` session and CSRF cookies).
- Redact the token segment in `/sub/<token>/<slug>.sgmodule` and `/sub-asset/<token>/<sha256>.js` from all access/error logs.
- Disable shared CDN caching for `/sub/*` and `/sub-asset/*`.
- Restrict `/api/*` and the management UI to trusted networks or an extra auth proxy where possible.

## 3. Encrypted Backup, Verification, and Restore Drill

```bash
# Online consistent encrypted backup (creates 0600 file, refuses overwrite)
docker compose run --rm -v "$PWD/backups:/backups" modora backup /backups/modora-$(date -u +%Y%m%dT%H%M%SZ).enc --encrypt

# Verify live database integrity, migration version, and master key canary
docker compose run --rm modora verify

# Restore into a new/staging volume (keep the faulty volume intact!)
docker compose run --rm -v "$PWD/backups:/backups" modora restore /backups/<snapshot>.enc --decrypt --force
docker compose run --rm modora verify
```

> Store `secrets/master.key` separately from database backups. Losing the master key makes encrypted sources, arguments, releases, script snapshots, and notification URLs permanently unrecoverable.

## 4. Upgrade & Rollback

1. Record the current image tag/digest and active subscription SHA-256 hashes.
2. Pause unattended mode (in Settings → 无人值守) and stop writes.
3. Run an encrypted backup (`modora backup ... --encrypt`) and confirm `modora verify` reports `"integrity_ok": true` and `"key_valid": true`.
4. Build the new image, test restore + migration on an isolated staging volume first.
5. Start the new container (`docker compose up -d`), check `/readyz`, verify login, preview, and `/sub/<token>/<slug>.sgmodule` download.
6. If incompatible, stop the new container, keep the volume for inspection, restore the pre-upgrade encrypted backup onto a fresh volume with the original key and previous image.

## 5. MCP Integration (AI Agents)

Create a least-privilege API token in **设置 → 自动化密钥** (`read`, `write_draft`, `publish`, `rollback`).

- **HTTP transport**: `POST /api/v1/mcp` with `Authorization: Bearer <token>` and `Content-Type: application/json` (JSON-RPC 2.0).
- **Stdio transport**:

```json
{
  "mcpServers": {
    "modora": {
      "command": "modora",
      "args": ["mcp"],
      "env": {
        "MODORA_DB": "/data/modora.db",
        "MODORA_KEY_FILE": "/run/secrets/modora_key",
        "MODORA_PUBLIC_URL": "https://modora.example.com",
        "MODORA_API_TOKEN": "mod_tok_your_scoped_token"
      }
    }
  }
}
```

## 6. iPhone Real-Device Acceptance

Complete every checklist item in `../DEVELOPMENT.md` Section 11 against a dedicated test subscription and sanitized fixtures before migrating existing native Surge modules.
