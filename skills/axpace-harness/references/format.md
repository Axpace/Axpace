# Axpace harness bundle (`axpace-harness/1`)

A harness is the user's working environment for an agent, written down so another person's agent can set it up: how the user works, the rules the agent follows, the skills, tools and MCP servers it relies on, and how to install them. It is a folder of **text documents only**.

```text
HARNESS.md                    required: frontmatter + the sections below
rules/AGENTS.md               instruction files, cleaned (rules/CLAUDE.md, rules/GEMINI.md, …)
skills/<name>/SKILL.md        skills; text references may sit beside them (skills/<name>/references/*.md)
commands/<name>.md            slash commands / prompts
agents/<name>.md              subagent definitions
mcp/servers.json              MCP servers: name, command/url, args; env values left empty
settings/<agent>.json|.toml   permission mode, sandbox, model, hooks — no tokens, no machine paths
```

Allowed extensions: `.md .markdown .txt .json .toml .yaml .yml`. No scripts, binaries, hidden directories, `.env*`, `auth.json`, `credentials*`, keys, histories or databases. At most 100 files and 2 MiB in total. A skill's scripts are not shared; describe in `HARNESS.md` where to get them (public repository, `npx skills add …`).

## HARNESS.md

```markdown
---
name: Careful full-stack reviewer          # listing title (required)
description: One or two sentences: who it suits and what it does well.   # required
category: Engineering                       # Engineering, Research, Writing, Design, Data, Operations, …
agent: claude-code                          # claude-code | codex | cursor | gemini-cli | any
tools: [git, pytest, playwright]            # public listing chips
use_cases: [Code review, Refactoring]
tags: [python, react]
---
# <name>

## Working style
How the user works with the agent: planning vs. acting first, how much to ask, granularity of steps,
verification before reporting, language and tone, commit/PR habits, what they always or never want.
Write observed habits, each with its basis (session evidence, rule file, or "stated by the user").

## Rules
The essential rules from rules/*, summarised. Point to the full files.

## Workflows
Repeated procedures as numbered steps: trigger → steps → verification → output.

## Tools, MCP servers and skills
| Name | Kind | Purpose | Source / install | Needs secret |
| --- | --- | --- | --- | --- |

## Setup
1. Prerequisites (agent version, runtimes).
2. File placement, per agent:

| Bundle path | Claude Code | Codex |
| --- | --- | --- |
| rules/CLAUDE.md or rules/AGENTS.md | `./CLAUDE.md` or `~/.claude/CLAUDE.md` | `./AGENTS.md` or `~/.codex/AGENTS.md` |
| skills/<name>/ | `.claude/skills/<name>/` | `~/.agents/skills/<name>/` |
| commands/<name>.md | `.claude/commands/` | `~/.codex/prompts/` |
| mcp/servers.json | `.mcp.json` | `[mcp_servers]` in `~/.codex/config.toml` |

3. Secrets to provide yourself, by environment-variable name only.
4. How to check the setup works.

## Limits
What was left out, what is machine-specific, what could not be verified.
```

The server re-checks paths, size and known secret patterns, redacts what it finds, and encrypts the bundle at rest. Redaction is pattern-based: a secret inside free text can still slip through, so the agent and the user must read the bundle before upload.

## Visibility

| Value | Listed in browse | Opened by link / ID | Who can fetch |
| --- | --- | --- | --- |
| `public` | yes | yes | any signed-in user |
| `unlisted` | no | yes | anyone who has the ID |
| `private` | no | owner only | owner |

Publishing again with the same receipt (or `--id`) replaces the files and increments `version`; old versions are not kept.

## API (agent connection token)

`AXPACE_TOKEN` is an agent connection token created in Axpace (Connections). It identifies the user; harness requests use it as `Authorization: Bearer`.

| Method | Path | Body / result |
| --- | --- | --- |
| `POST` | `/api/v1/connector/harnesses` | `{document, files:[{path,text}], visibility, title?, summary?, category?}` → environment with `harness` manifest and `warnings` |
| `PUT` | `/api/v1/connector/harnesses/{id}` | same body; owner only; new version |
| `GET` | `/api/v1/connector/harnesses[?mine=true]` | listings without file contents |
| `GET` | `/api/v1/connector/harnesses/{id}` | listing + `harness.document` + `harness.files` |

Signed-in web users use `GET /api/v1/environments/{id}/harness`, `POST /api/v1/harnesses/preview`, and `PUT /api/v1/environments/{id}` (to change `visibility`).
