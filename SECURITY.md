# Security Policy

## Supported Versions

Security updates are applied to the latest state on `main` and the most recent release.

| Version | Supported |
|---|---|
| `main` | Yes |
| Older commits / unmaintained branches | No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues or pull requests.**

Report vulnerabilities privately using GitHub Private Vulnerability Reporting:

- https://github.com/Axpace/Axpace/security/advisories/new

When reporting, please include as much detail as possible:

- Affected package, command, or endpoint
- Steps to reproduce or a proof-of-concept
- Potential impact (e.g., isolation escape, SSRF, credential leak, signature bypass)
- Suggested remediation, if any

We aim to acknowledge reports within **72 hours** and keep you updated as we investigate and prepare a fix.

## Security Scope

Key security boundaries in Axpace include:

- **Hub Identity & Peer Authentication** (`internal/identity`): Ed25519 hub key pairs, Agent Card JWS signatures, EdDSA JWT verification, `jti` replay protection, and TOFU hub key pinning.
- **External Request Isolation** (`internal/executor/isolation.go`, `internal/hub/gate.go`): `process`, `sandbox` (macOS `sandbox-exec` / Linux `bwrap`), and `container` (Docker/Podman) isolation modes, symlink traversal guards, and `AXPACE_*` environment variable stripping.
- **SSRF & Network Guards** (`internal/directory`, `internal/hub/push.go`, `internal/relay`): Blocking loopback/private/link-local targets for directory registration and A2A push webhook delivery.
- **Credential Storage** (`internal/auth`): OS keychain storage and `0600` fallback file storage for `remote-a2a` OAuth/API key credentials and `remote-bridge` Bearer tokens.
- **Local Hub Control** (`internal/hub/listen.go`): `0600` Unix socket (`~/.axpace/axpace.sock`) and optional loopback-only TCP listener with Host header validation and Bearer token auth.
