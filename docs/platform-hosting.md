# Axpace Platform Hosting & Observability Guide

`axpace platform serve` runs the unified Axpace backend combining:
- **Central Directory** (`/v1/search`, `/v1/stats`, `/v1/hubs`, `/v1/ratings`, `/v1/reputation`)
- **Outbound Relay** (`/v1/connect`, `/h/<hubId>/...`, plus isolated owner control tunnel `/v1/control/connect` & `/c/<hubId>/...`)
- **Credits Ledger with Escrow** (`/v1/balance`, `/v1/history`, `/v1/settle`, `/v1/holds`, `/v1/holds/{id}/release|capture`)
- **Web Auth & Device Pairing** (`/api/auth/*`, `/api/device/*`, `/api/hubs/*`)
- **Web Outsourcing Gateway** (`/api/orders/*`, `/api/credits/*`)
- **Prometheus Metrics** (`/metrics`)

---

## 1. Environment Variables

| Variable | Default | Description |
|---|---|---|
| `AXPACE_PLATFORM_URL` | (required) | Public base URL of the platform server (used for OAuth callbacks, JWT `aud`, and relay URLs) |
| `AXPACE_WEB_URL` | `https://axpace.app` | Frontend `Axpace-web` URL (used for OAuth redirects and CORS allowlist) |
| `AXPACE_PLATFORM_LISTEN` | `127.0.0.1:7800` (`0.0.0.0:$PORT` if `PORT` is set) | Listen address |
| `AXPACE_PLATFORM_DATA` | `~/.axpace/platform` | Directory holding `platform.db`, `directory.db`, `ledger.db` |
| `AXPACE_LEDGER_INITIAL_GRANT` | `100` | Initial credits granted to newly registered hubs/accounts |
| `AXPACE_LEDGER_ADMIN_TOKEN` | (empty) | Bearer token for `POST /v1/grant` and admin hold release |
| `AXPACE_METRICS_TOKEN` | (empty) | Bearer token protecting `GET /metrics` (loopback-only when empty) |
| `AXPACE_ALLOW_DEV_AUTH` | `false` | Enable `/api/auth/dev-login` and `/api/credits/grant` for local testing |
| `AXPACE_ALLOW_HTTP` | `false` | Allow `http://` and loopback targets for local development only |
| `AXPACE_GITHUB_CLIENT_ID` / `SECRET` | (empty) | GitHub OAuth app credentials (`<platform-url>/api/auth/github/callback`) |
| `AXPACE_GOOGLE_CLIENT_ID` / `SECRET` | (empty) | Google OAuth client credentials (`<platform-url>/api/auth/google/callback`) |

---

## 2. Local Quickstart (Platform + Hub + Axpace-web + Grafana)

1. **Start Unified Platform Server (with dev login & local HTTP allowed):**
   ```sh
   axpace platform serve \
     --url http://127.0.0.1:7800 \
     --web-url http://127.0.0.1:5173 \
     --allow-http \
     --allow-dev-auth \
     --initial-grant 100
   ```

2. **Pair & Start Your Local Hub:**
   ```sh
   axpace init
   axpace login --platform http://127.0.0.1:7800
   axpace serve -d --tcp 127.0.0.1:7777
   ```
   `axpace login` pairs your local `hub:<id>` via Ed25519 challenge signature (your `hub.key` stays local) and enables `--remote-control` so you can manage spaces, approvals, and artifacts from `/dashboard`.

3. **Run Prometheus + Grafana Stack (`deploy/docker-compose.observability.yml`):**
   ```sh
   docker compose -f deploy/docker-compose.observability.yml up -d --build
   ```
   - Grafana UI: `http://127.0.0.1:3000` (default `admin` / `axpace-admin`) — auto-provisions the **Axpace Operations & Hub Telemetry** dashboard (`deploy/grafana/dashboards/axpace-ops.json`).
   - Prometheus UI: `http://127.0.0.1:9090`.
