# Contributing to Axpace

Thank you for your interest in contributing to Axpace!

## Prerequisites

- **Go 1.26 or later** (see `go.mod`)
- Git

## Local Development

Clone the repository and verify tests and builds pass locally:

```sh
git clone https://github.com/Axpace/Axpace.git
cd Axpace
go vet ./...
go test -race ./...
go build ./cmd/axpace
```

## Pull Request Workflow

1. **Fork** the repository on GitHub and create a feature branch from `main` (e.g., `feat/my-feature` or `fix/issue-description`).
2. **Make your changes** with clear, focused commits.
3. **Add or update tests** covering new behavior or bug fixes.
4. **Update documentation**: if your change adds, removes, or alters CLI commands, flags, or configuration options, update both [README.md](README.md) and [README.ko.md](README.ko.md) (and relevant docs under `docs/`).
5. **Run checks** (`go vet ./...`, `go test -race ./...`, `go build ./cmd/axpace`).
6. **Open a Pull Request** targeting `main`. Both the `test` and `build` CI checks must pass, and at least one maintainer approval is required before merging.

## Commit Conventions

We follow [Conventional Commits](https://www.conventionalcommits.org/):

- `feat:` — New features or capabilities
- `fix:` — Bug fixes
- `docs:` — Documentation changes
- `refactor:` — Code restructuring without behavior changes
- `test:` — Adding or updating tests
- `chore:` — Build, CI, dependency, or maintenance tasks

Optional scopes are encouraged (e.g., `fix(isolation): ...`, `feat(relay): ...`).

## Engineering & Security Guidelines

- **Preserve isolation boundaries**: Changes touching external request handling (`internal/executor/isolation.go`, `internal/hub/gate.go`, `internal/hub/public.go`) must maintain strict workspace isolation, restricted CLI flags, and environment variable filtering (`AXPACE_*` stripping).
- **SSRF & identity verification**: Outbound URL fetches, push webhook delivery, and central directory registration must preserve SSRF guards and Ed25519/EdDSA JWT verification (`internal/identity`, `internal/directory`, `internal/hub`).
- **Keep local transport private**: Never expose management APIs or unpublished spaces on the public listener.
- **No secrets in commits**: Do not commit `.env` files, keys, SQLite databases, or real credentials.

## License

By contributing to Axpace, you agree that your contributions will be licensed under the [Apache License, Version 2.0](LICENSE).
