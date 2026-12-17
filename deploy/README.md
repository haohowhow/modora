# Modora Deployment Notes

Refer to Section 10 of `DEVELOPMENT.md` for full deployment, upgrade, and recovery workflows.

## Quick Local Container Smoke Check

```bash
umask 077
mkdir -p secrets
if [ ! -e secrets/master.key ]; then openssl rand -hex 32 > secrets/master.key; fi
cp .env.example .env
# Edit .env with MODORA_VERSION and MODORA_PUBLIC_URL before starting
docker compose config --quiet
docker compose build
docker compose run --rm modora migrate
docker compose run --rm modora admin init
docker compose up -d
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

## Reverse Proxy Requirements

- Forward HTTPS traffic to `127.0.0.1:8765`.
- Never log the download token segment in `/sub/<token>/<slug>.sgmodule`.
- Disable shared CDN caching for `/sub/*`.
- Protect `/api/*` and the management UI with network restrictions or additional authentication.
