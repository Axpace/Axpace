"""Explicit local-only demo provisioning; generated passwords stay in .local/."""
import json
import os
import secrets

from . import config, db, harness
from .security import encrypt, password_hash

SAMPLES = [
    ('Careful reviewer', 'Plans first, keeps diffs small and runs tests before reporting back.', 'Engineering', 'claude-code', ['git', 'pytest', 'playwright']),
    ('Codex refactor loop', 'Read-only first pass, explicit approvals, then batch refactors with checks.', 'Engineering', 'codex', ['git', 'ripgrep']),
    ('Source-first researcher', 'Cites primary sources, keeps a findings log and flags uncertainty.', 'Research', 'any', ['web search', 'notes']),
    ('Docs editor', 'Short sentences, consistent terms, tone review before publishing.', 'Writing', 'claude-code', ['markdown']),
    ('Design handoff', 'Turns frames into specs with tokens and component states.', 'Design', 'any', ['figma']),
    ('SQL analyst', 'Checks schemas before querying and explains every metric it reports.', 'Data', 'codex', ['postgres', 'python']),
]


def document(name, description, category, agent, tools):
    rows = ''.join(f'| {t} | tool | daily use |\n' for t in tools)
    return f"""---
name: {name}
description: {description}
category: {category}
agent: {agent}
tools: {json.dumps(tools)}
---
# {name}

## Working style
- Plan before acting; confirm destructive steps.
- Verify with tests or sources before reporting.
- Keep messages short; lead with the result.

## Workflows
1. Read the request and the relevant files.
2. Make the smallest change that works.
3. Run checks, then summarise what changed.

## Tools, MCP servers and skills
| Name | Kind | Purpose |
| --- | --- | --- |
{rows}
## Setup
| Bundle path | Claude Code | Codex |
| --- | --- | --- |
| rules/AGENTS.md | `./CLAUDE.md` | `./AGENTS.md` |
"""


def seed():
    if config.MODE != 'local': raise RuntimeError('This seed is only for AXPACE_MODE=local')
    db.meta.create_all(db.engine)
    with db.tx() as conn:
        if db.rows(conn, db.profiles):
            print('Local accounts already exist; see .local/demo-accounts.json')
            return
        accounts, users = [], []
        for email, name in [('buyer@axpace.local', 'Alex Kim'), ('creator@axpace.local', 'Jin Park'), ('studio@axpace.local', 'Studio Orbit')]:
            password = secrets.token_urlsafe(14)
            users.append(db.add(conn, db.profiles, email=email, display_name=name, bio='', password_hash=password_hash(password)))
            accounts.append({'email': email, 'password': password, 'display_name': name})
        for index, sample in enumerate(SAMPLES):
            bundle, listing, _ = harness.validate(document(*sample), [{'path': 'rules/AGENTS.md', 'text': '# Rules\n\n- Ask before deleting files.\n- Never commit secrets.\n'}])
            bundle |= {'version': 1, 'updated_at': db.now()}
            data = {k: listing[k] for k in ('tools', 'roles', 'steps', 'use_cases', 'tags', 'agent')} | {
                'public_fields': ['tools', 'roles', 'steps', 'use_cases'], 'visibility': 'public', 'cover_color': '#e9efff',
                'harness': harness.manifest(bundle), 'harness_cipher': encrypt(json.dumps(bundle))}
            db.add(conn, db.environments, creator_id=users[index % len(users)]['id'], title=listing['title'], summary=listing['summary'],
                   category=listing['category'], data=data)
        path = config.DATA / 'demo-accounts.json'
        with path.open('x') as f:
            os.chmod(path, 0o600)
            json.dump(accounts, f, ensure_ascii=False, indent=2)
    print('Created local test accounts and sample harnesses. Credentials: .local/demo-accounts.json')


if __name__ == '__main__': seed()
