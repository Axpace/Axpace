"""Harness sharing: agents publish documents with their connection token; visibility decides who can set them up."""
import json

from test_flows import api, call, connection  # noqa: F401  (pytest fixture)
from axpace import db

DOCUMENT = """---
name: Careful reviewer
description: Plans first, edits small diffs, runs tests before reporting.
category: Engineering
agent: claude-code
tools: [git, pytest]
use_cases: [Code review]
---
# Careful reviewer

## Working style
Ask before destructive commands. OPENAI_API_KEY=sk-live-abcdefghijklmnopqrstuv
max_tokens: 100000
"""


def publish(api, token, visibility='public', ident=None, **extra):
    body = {'document': DOCUMENT, 'visibility': visibility,
            'files': [{'path': 'skills/review/SKILL.md', 'text': '---\nname: review\ndescription: Review diffs\n---\nRead the diff.'},
                      {'path': 'mcp.json', 'text': json.dumps({'mcpServers': {'gh': {'command': 'gh-mcp', 'env': {'GITHUB_TOKEN': 'ghp_' + 'a' * 30}}}})}],
            **extra}
    return call(api, token, 'PUT' if ident else 'POST', '/connector/harnesses' + (f'/{ident}' if ident else ''), json=body)


def test_publish_redacts_and_shares_by_visibility(api):
    _, token = connection(api)
    _, other = connection(api, 'buyer')
    saved = publish(api, token)
    assert saved['title'] == 'Careful reviewer' and saved['category'] == 'Engineering' and saved['agent'] == 'claude-code'
    assert 'redacted' in saved['warnings'] and saved['harness']['version'] == 1
    assert 'review' in saved['tools'] and 'harness_cipher' not in saved
    with db.tx() as conn:
        stored = json.dumps(db.one(conn, db.environments, saved['id']))
    assert 'Ask before destructive' not in stored, 'Bundle must be encrypted at rest'

    fetched = call(api, other, 'GET', f"/connector/harnesses/{saved['id']}")
    bundle = fetched['harness']
    assert 'sk-live' not in bundle['document'] and 'max_tokens: 100000' in bundle['document']
    assert 'ghp_' not in json.dumps(bundle['files']) and [f['path'] for f in bundle['files']] == ['skills/review/SKILL.md', 'mcp.json']
    assert call(api, 'buyer', 'GET', f"/environments/{saved['id']}")['harness']['version'] == 1
    assert [h['id'] for h in call(api, other, 'GET', '/connector/harnesses')] == [saved['id']]
    assert 'document' not in json.dumps(call(api, 'buyer', 'GET', '/catalog'))

    unlisted = publish(api, token, 'unlisted', saved['id'])
    assert unlisted['harness']['version'] == 2
    assert call(api, other, 'GET', '/connector/harnesses') == []
    assert call(api, 'buyer', 'GET', '/catalog')['environments'] == []
    assert call(api, other, 'GET', f"/connector/harnesses/{saved['id']}")['harness']['version'] == 2

    publish(api, token, 'private', saved['id'])
    call(api, other, 'GET', f"/connector/harnesses/{saved['id']}", 404)
    call(api, 'buyer', 'GET', f"/environments/{saved['id']}", 404)
    assert call(api, token, 'GET', f"/connector/harnesses/{saved['id']}")['harness']['version'] == 3
    assert len(call(api, token, 'GET', '/connector/harnesses?mine=true')) == 1
    publish_other = {'document': DOCUMENT}
    call(api, other, 'PUT', f"/connector/harnesses/{saved['id']}", 404, json=publish_other)


def test_web_edit_keeps_bundle_and_controls_visibility(api):
    _, token = connection(api)
    saved = publish(api, token, 'private')
    body = {k: saved[k] for k in ('title', 'summary', 'category', 'tools', 'roles', 'steps', 'use_cases')} | {'visibility': 'public'}
    updated = call(api, 'creator', 'PUT', f"/environments/{saved['id']}", json=body)
    assert updated['visibility'] == 'public' and updated['harness']['version'] == 1
    assert call(api, 'buyer', 'GET', f"/environments/{saved['id']}")['harness']['document'].startswith('---')


def test_rejects_unsafe_files(api):
    _, token = connection(api)
    for path in ('../etc/passwd.md', '/abs.md', '.env', 'auth.json', 'keys/id_ed25519', 'run.sh', '.claude/settings.json', 'HARNESS.md'):
        call(api, token, 'POST', '/connector/harnesses', 422, json={'document': DOCUMENT, 'files': [{'path': path, 'text': 'x'}]})
    call(api, token, 'POST', '/connector/harnesses', 422, json={'document': '# No metadata'})
    assert call(api, token, 'POST', '/connector/harnesses', json={'document': '# Titled\n', 'summary': 'Given separately'})['title'] == 'Titled'
    call(api, token, 'POST', '/connector/harnesses', 413, json={'document': DOCUMENT, 'files': [{'path': 'big.md', 'text': 'x' * (2 * 1024 * 1024)}]})


def test_owner_deletes_harness(api):
    _, token = connection(api)
    saved = publish(api, token)
    call(api, 'buyer', 'DELETE', f"/environments/{saved['id']}", 404)
    call(api, 'creator', 'DELETE', f"/environments/{saved['id']}")
    call(api, 'creator', 'GET', f"/environments/{saved['id']}", 404)
