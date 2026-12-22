# AGENTS.md

Guidance for coding agents working in the **Axpace** repository.

## Overview

**Axpace** is a Go (**1.26+**) CLI hub implementing **A2A v1.0** (`github.com/a2aproject/a2a-go/v2`) to connect local and remote AI agent **Spaces** (`claude`, `codex`, `agy`, `gemini`, `opencode`, `cursor`, `goose`, `aider`, `exec`, declarative custom YAML runners, `mailbox`, `remote-a2a`, `remote-bridge`, `human`, `echo`).

A single `axpace` binary serves:
- Local hub control plane over a `0600` Unix socket (`~/.axpace/axpace.sock`) and optional loopback TCP
- Public A2A entrance (`127.0.0.1:7780` or outbound Relay) for published Spaces
- MCP stdio server (`axpace mcp`) and Streamable HTTP MCP bridge (`/bridge/<space>/mcp`)
- Central Directory (`axpace directory serve`), Relay (`axpace relay serve`), and Credit Ledger (`axpace credits serve`)

## Build, Vet & Test Commands

```sh
go vet ./...
go test -race -count=1 ./...
go build ./cmd/axpace
```

Cross-platform build verification (matches `.github/workflows/ci.yml`):

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/axpace
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./cmd/axpace
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/axpace
```

**Test tips:**
- On macOS, Unix domain socket paths have a 104-byte `sun_path` limit; always use short `/tmp` paths in tests (see `tempSock` / `shortSock` helpers in existing tests) rather than `t.TempDir()`.
- Prefer running `go test -race -count=1 ./...` when modifying concurrency, SQLite state, or hub/relay networking.

## Repository Structure

| Path | Purpose |
|---|---|
| `cmd/axpace/` | Cobra CLI commands, daemon/autostart, and CLI E2E tests |
| `internal/config/` | `config.yaml` schema, Space/Isolation/Approval validation, `~/.axpace/runners/*.yaml` custom runner loader |
| `internal/executor/` | `CLIDriver` registry (`driver.go`, `drivers_builtin.go`, `driver_custom.go`), `CLI`, `Mailbox`, `Proxy`, `Echo`, OS/container isolation (`isolation.go`) |
| `internal/hub/` | Hub assembly, `/a/{name}` & `/p/{peer}/{space}` routing, approval `gate`, `public` listener, `bridge`, `push` webhooks, SQLite `recovery`, `credits`, `directory` |
| `internal/identity/` | Ed25519 hub key pair, Agent Card JWS signing/verification, EdDSA JWT tokens & `jti` replay protection |
| `internal/auth/` | Remote A2A OAuth2/OIDC/API-key/HTTP auth, client interceptor, OS keychain & `0600` credential store |
| `internal/catalog/` | Fetching & verifying peer Agent Cards and `/axpace/agents` catalogs |
| `internal/directory/` | Central Directory server and client |
| `internal/ledger/` | Central Credit Ledger server and dual-signed Ed25519 receipts |
| `internal/mcpserver/` | Axpace MCP tools (`list_spaces`, `find_spaces`, `propose_recipients`, `send_message`, `list_work`, `watch_work`, etc.) |
| `internal/relay/` | WebSocket + yamux outbound relay server and client |
| `internal/store/` | SQLite persistence (`axpace.db`: tasks, `cli_sessions`, approvals, proposals, catalog, push configs, ledger) |
| `deploy/` | `Dockerfile.sandbox`, `fly.toml`, `axpace-directory.service` |
| `docs/` | `design.md`, `architecture.html`, `roadmap.md`, `directory-hosting.md` |
| `skills/axpace/SKILL.md` | Agent skill definition for using `axpace` CLI |
| `assets/` | Official Axpace SVG icon (`assets/icon.svg`) |

## Core Architectural & Security Invariants

1. **Control Plane vs. Public Entrance**
   - Local management and owner endpoints listen on `~/.axpace/axpace.sock` (`0600`, no token).
   - Optional loopback TCP (`--tcp`) must validate loopback binding, `Host` header, and `tcp.token` Bearer auth.
   - The public listener (`internal/hub/public.go`) must expose **only** published Space cards/endpoints, `/axpace/agents`, `/axpace/jwks.json`, `/axpace/push/{task}`, and `/bridge/<space>/mcp`. Never expose management APIs or unpublished Spaces publicly.

2. **External Request Isolation**
   - Owner-local CLI invocations run in `space.Cwd` (with MCP injection where supported).
   - Remote peer requests to published CLI Spaces run via a separate `CLI` executor instance inside `~/.axpace/work/<space>/<context>` with no socket/MCP access, `AXPACE_*` env vars stripped, and symlink-safe `os.OpenRoot` file handling.
   - Runners with `HasNativeRestrict == false` **must** require `--isolation sandbox` or `--isolation container` when published (`cmd/axpace/peercmds.go` and defense-in-depth check in `executor.CLI.Execute`).
   - Do **not** pass nested CLI sandboxes (`codex --sandbox`, `agy --sandbox`) when already running inside an outer `sandbox` or `container` isolation mode.

3. **Outbound Peer Safety & Identity**
   - Outbound requests and replies to peer Spaces must always go through explicit user confirmation (`Propose` → `Choose`).
   - Preserve Ed25519 Agent Card JWS verification, EdDSA JWT `jti` replay protection, and TOFU known-hub key pinning.

4. **SSRF Protection**
   - Preserve loopback/private/link-local target blocking in directory registration (`internal/directory`) and A2A push webhook delivery (`internal/hub/push.go`). Only bypass via explicit test-only flags (`AllowHTTP`, `AllowLocalPush`).

5. **Custom Runner Env Safety**
   - Never forward `CustomRunner.Env` into remote (`process`/`sandbox`/`container`) invocations; container mode must only forward explicitly allowlisted `Isolation.PassEnv` keys. Always reject `AXPACE_*` environment keys.

## Extending Local CLI Runners

- **Built-in drivers**: Add the constant to `internal/config/config.go` (`BuiltinCLIRunners` and `SupportedRunners`) and implement `CLIDriver` in `internal/executor/drivers_builtin.go` (registered via `init()`).
- **Custom YAML runners**: Stored in `~/.axpace/runners/*.yaml` (`internal/config/runners.go`, `internal/executor/driver_custom.go`) and reloaded live on `Hub.Reload`.
- **Binary resolution**: Always resolve the default executable from `driver.Info().DefaultBin` (e.g., `cursor` → `agent`), never assume `bin == space.Runner`.
- **Package boundaries**: Keep `internal/executor` free of imports from `internal/hub` to avoid import cycles; shared runner schemas belong in `internal/config`.

## Workflow & Conventions

- **`main` is branch-protected**: `CI/test` and `CI/build` checks must pass on a Pull Request before merging. Never push directly to `main`.
- **Commits**: Use [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
- **CLI Localization**: User-facing CLI help, prompts, and error strings default to English with Korean locale support via `tr(en, ko)` / `trf(en, ko, ...)` (`AXPACE_LANG=ko|en`, falling back to `LC_ALL` / `LC_MESSAGES` / `LANG`).
- **Docs Sync**: When adding or changing CLI commands, flags, runners, or config fields, update both [README.md](README.md) and [README.ko.md](README.ko.md) (and [skills/axpace/SKILL.md](skills/axpace/SKILL.md) if relevant).
- **Hygiene**: Never commit `.DS_Store`, `.obsidian/`, `.env*`, `*.db*`, `.cloudflare/`, or credentials/keys.
