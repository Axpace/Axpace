"""Validate shared harness bundles as inert text: never resolve links or run bundled scripts."""
import json
import re
from pathlib import PurePosixPath

import yaml
from fastapi import HTTPException

from .imports import clean

FORMAT = 'axpace-harness/1'
LIMIT = 2 * 1024 * 1024
MAX_FILES = 100
VISIBILITY = ('public', 'unlisted', 'private')
TEXT = ('.md', '.markdown', '.txt', '.json', '.toml', '.yaml', '.yml')
# Files that commonly hold credentials or machine state, even when their extension looks harmless.
BLOCKED = re.compile(r'^(?:\.env.*|auth\.json|credentials?.*|.*\.pem|.*\.key|id_[a-z0-9]+|\.netrc|\.npmrc|\.pypirc|history.*|.*\.sqlite|.*\.db)$', re.I)
TOKENS = re.compile(r'(?:sk-[\w-]{16,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|xox[abprs]-[\w-]{10,}|AKIA[0-9A-Z]{16}|AIza[\w-]{30,}'
                    r'|Bearer\s+[\w.~+/-]{8,}=*|-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----)', re.I)
ASSIGNED = re.compile(r'(?im)^(\s*(?:export\s+)?[\w.-]*(?:api[_-]?key|token|secret|password|passwd)[\w.-]*\s*[:=]\s*)(["\']?)(?!\[REDACTED\]|\$|\d+\b|(?:true|false|null|none)\b)[^\s"\'#]{6,}\2')
LISTS = ('tools', 'roles', 'steps', 'use_cases', 'tags')


def redact(text):
    text, first = TOKENS.subn('[REDACTED]', text)
    text, second = ASSIGNED.subn(lambda m: m[1] + m[2] + '[REDACTED]' + m[2], text)
    return text, bool(first or second)


def frontmatter(text):
    match = re.match(r'^---\s*\n(.*?)\n---\s*(?:\n|$)(.*)', text, re.S)
    if not match: return {}, text
    tokens = list(yaml.scan(match[1]))
    if any(isinstance(t, (yaml.tokens.AliasToken, yaml.tokens.AnchorToken, yaml.tokens.TagToken)) for t in tokens):
        raise HTTPException(422, 'HARNESS.md frontmatter cannot use YAML aliases or custom tags')
    meta = yaml.safe_load(match[1]) or {}
    if not isinstance(meta, dict): raise HTTPException(422, 'HARNESS.md frontmatter must be a mapping')
    return clean(meta), match[2]


def strings(value, limit=40, size=180):
    if isinstance(value, str): value = [value]
    if not isinstance(value, list): return []
    return [str(v).strip()[:size] for v in value if str(v).strip()][:limit]


def safe_path(name):
    name = name.replace('\\', '/').strip()
    parts = PurePosixPath(name).parts
    if not name or name.startswith('/') or re.match(r'^[A-Za-z]:', name) or '..' in parts or any(p.startswith('.') and p != '.' for p in parts[:-1]):
        raise HTTPException(422, f'Unsupported file path: {name[:200]}')
    if BLOCKED.match(parts[-1]): raise HTTPException(422, f'Credential or machine-state file is not shareable: {parts[-1][:200]}')
    if PurePosixPath(name).suffix.lower() not in TEXT: raise HTTPException(422, f'Only text documents can be shared: {parts[-1][:200]}')
    return str(PurePosixPath(*parts))


def validate(document, files=()):
    """Return a cleaned bundle plus listing metadata. Raises on unsafe paths or oversized bundles."""
    files = list(files)
    if len(files) > MAX_FILES: raise HTTPException(422, f'A harness can include at most {MAX_FILES} files')
    if len(document.encode()) + sum(len(f['text'].encode()) for f in files) > LIMIT: raise HTTPException(413, 'Harness exceeds 2 MiB')
    redacted = False
    document, hit = redact(document.lstrip('﻿').strip()); redacted |= hit
    if not document: raise HTTPException(422, 'HARNESS.md is required')
    meta, body = frontmatter(document)
    cleaned, seen = [], set()
    for item in files:
        path = safe_path(item['path'])
        if path.lower() == 'harness.md' or path in seen: raise HTTPException(422, f'Duplicate harness file: {path}')
        seen.add(path)
        text, hit = redact(item['text'].lstrip('﻿')); redacted |= hit
        if path.lower().endswith('.json'):
            try: value = json.loads(text) if text.strip() else None
            except ValueError: raise HTTPException(422, f'Invalid JSON: {path}')
            if value is not None:
                safe = clean(value)
                if safe != value: redacted = True
                text = json.dumps(safe, ensure_ascii=False, indent=2)
        cleaned.append({'path': path, 'text': text})
    if '[REDACTED]' in document or any('[REDACTED]' in f['text'] for f in cleaned): redacted = True
    skills = sorted({PurePosixPath(f['path']).parent.name for f in cleaned if PurePosixPath(f['path']).name.lower() == 'skill.md'})
    title = str(meta.get('name') or meta.get('title') or '').strip()[:180]
    if not title:
        heading = re.search(r'^#\s+(.+)$', body, re.M)
        title = heading[1].strip()[:180] if heading else ''
    summary = str(meta.get('description') or meta.get('summary') or '').strip()[:4000]
    listing = {'title': title, 'summary': summary, 'category': str(meta.get('category') or 'General').strip()[:80] or 'General',
               'agent': str(meta.get('agent') or 'any').strip()[:60] or 'any',
               **{name: strings(meta.get(name)) for name in LISTS}}
    listing['tools'] = list(dict.fromkeys(listing['tools'] + skills))[:40]
    warnings = (['redacted'] if redacted else []) + ([] if title and summary else ['missing_title_or_summary'])
    return {'format': FORMAT, 'document': document, 'files': cleaned}, listing, warnings


def manifest(bundle):
    """Small public description of a bundle, without file contents."""
    return {'format': bundle.get('format', FORMAT), 'version': bundle.get('version', 1), 'updated_at': bundle.get('updated_at'),
            'files': [{'path': f['path'], 'bytes': len(f['text'].encode())} for f in bundle.get('files', [])]}
