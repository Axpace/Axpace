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
| `AXPACE_METRICS_TOKEN` | (empty) | Bearer token protecting public `GET /metrics` (loopback-only when empty) |
| `AXPACE_METRICS_LISTEN` | (empty) | Optional dedicated internal-only `/metrics` listener (e.g. `:9091` for Fly.io `[metrics]`), restricted to private/loopback networks |
| `AXPACE_DIRECTORY_EXTRA_AUDIENCES` | (empty) | Comma-separated alias URLs accepted as directory JWT `aud` (e.g. `https://directory.axpace.app`) |
| `AXPACE_PLATFORM_AUTH_RPM` / `ORDER_RPM` / `API_RPM` | `30` / `30` / `120` | Per-IP rate limits for `/api/auth/*`, `/api/orders` writes, and general `/api/*` endpoints (`-1` disables) |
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

---

## 3. Production Operator-Only Grafana (Zero Extra Server)

In production, keep operational metrics strictly operator-only while exposing only public summary endpoints (`/healthz`, `/v1/stats`) to end users.

### Option A: Fly.io Managed Prometheus + Grafana (`fly-metrics.net`) — Recommended

`deploy/fly.platform.toml` binds a dedicated private metrics listener (`AXPACE_METRICS_LISTEN=:9091`) and enables Fly.io `[metrics]` scraping on port `9091`:

- **Public internet cannot reach port `9091`** (only port `7800` is exposed in `[http_service]`), and `ProtectPrivateHandler` additionally rejects any non-private/non-loopback source IP with `403 Forbidden`.
- **Public `https://api.axpace.app/metrics`** remains protected by `AXPACE_METRICS_TOKEN` (`401 Unauthorized` without a valid Bearer token).
- **Only authenticated Fly.io org members** can view dashboards at `https://fly-metrics.net`.

Setup steps:
1. Ensure a strong `AXPACE_METRICS_TOKEN` secret is configured on Fly.io:
   ```sh
   fly secrets set --app axpace-platform AXPACE_METRICS_TOKEN="$(openssl rand -hex 32)"
   ```
2. Deploy with `deploy/fly.platform.toml`:
   ```sh
   fly deploy . --config deploy/fly.platform.toml --ha=false --remote-only
   ```
3. Open **https://fly-metrics.net** (or run `fly dashboard metrics`), sign in with your Fly.io operator account, and import `deploy/grafana/dashboards/axpace-ops.json` (**Dashboards → New → Import**, then choose the **Prometheus on Fly** datasource).

### Option B: Grafana Cloud (Free Tier) / External Prometheus

If you prefer Grafana Cloud (or an external Prometheus/Alloy collector) over `fly-metrics.net`, scrape `https://api.axpace.app/metrics` using `AXPACE_METRICS_TOKEN`:

```yaml
scrape_configs:
  - job_name: axpace-platform
    scheme: https
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials: "<AXPACE_METRICS_TOKEN>"
    static_configs:
      - targets: ["api.axpace.app"]
```

Then import `deploy/grafana/dashboards/axpace-ops.json` into your private Grafana Cloud workspace and select your Grafana Cloud Prometheus datasource.
