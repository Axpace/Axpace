#!/usr/bin/env python3
"""Pack, publish, list and fetch Axpace harness bundles. Python 3.10+, standard library only.

A bundle is a directory with HARNESS.md and optional text documents (rules, skills, MCP lists, settings).
Nothing here installs a harness: `fetch` only writes into an empty directory for the agent to review.
"""
import argparse
import ipaddress
import json
import os
from pathlib import Path, PurePosixPath
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

LIMIT = 2 * 1024 * 1024
MAX_FILES = 100
TEXT = {'.md', '.markdown', '.txt', '.json', '.toml', '.yaml', '.yml'}
BLOCKED = re.compile(r'^(?:\.env.*|auth\.json|credentials?.*|.*\.pem|.*\.key|id_[a-z0-9]+|\.netrc|\.npmrc|\.pypirc|history.*|.*\.sqlite|.*\.db)$', re.I)
SUSPECT = re.compile(r'(?:sk-[\w-]{16,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|xox[abprs]-[\w-]{10,}|AKIA[0-9A-Z]{16}|AIza[\w-]{30,}|Bearer\s+\S{8,}'
                     r'|PRIVATE KEY-----|(?:api[_-]?key|token|secret|password)\s*[:=]\s*["\']?(?!\$|\d+\b)[^\s"\'#]{6,})', re.I)
RECEIPT = '.axpace-harness.json'


class HarnessError(Exception):
    pass


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def pack(folder):
    """Read a bundle directory into an API payload. Hidden files and non-text files are skipped and reported."""
    folder = Path(folder).expanduser().resolve()
    main = folder / 'HARNESS.md'
    if not main.is_file(): raise HarnessError(f'{main} is required')
    files, skipped, total = [], [], len(main.read_bytes())
    for path in sorted(folder.rglob('*')):
        if not path.is_file() or path == main: continue
        relative = PurePosixPath(path.relative_to(folder).as_posix())
        if path.is_symlink() or any(p.startswith('.') for p in relative.parts) or BLOCKED.match(relative.name) or relative.suffix.lower() not in TEXT:
            skipped.append(str(relative)); continue
        try: text = path.read_text(encoding='utf-8')
        except UnicodeDecodeError: skipped.append(str(relative)); continue
        total += len(text.encode())
        files.append({'path': str(relative), 'text': text})
    if len(files) > MAX_FILES: raise HarnessError(f'At most {MAX_FILES} files can be shared; found {len(files)}')
    if total > LIMIT: raise HarnessError(f'Bundle is {total} bytes; the limit is {LIMIT}')
    document = main.read_text(encoding='utf-8')
    suspects = [name for name, text in [('HARNESS.md', document)] + [(f['path'], f['text']) for f in files] if SUSPECT.search(text)]
    return {'document': document, 'files': files}, {'files': ['HARNESS.md'] + [f['path'] for f in files], 'bytes': total,
                                                     'skipped': skipped, 'possible_secrets': suspects}


class Client:
    def __init__(self):
        self.url = os.environ.get('AXPACE_URL', 'https://axpace.app').rstrip('/')
        parsed = urllib.parse.urlsplit(self.url)
        local = parsed.hostname == 'localhost'
        try: local = local or ipaddress.ip_address(parsed.hostname or '').is_loopback
        except ValueError: pass
        if parsed.scheme not in {'http', 'https'} or not parsed.hostname or parsed.username or parsed.password or parsed.query or parsed.fragment:
            raise HarnessError('AXPACE_URL must be an HTTP(S) service URL without credentials, query, or fragment')
        if parsed.scheme == 'http' and not local: raise HarnessError('Use HTTPS for a remote Axpace server')
        self.token = os.environ.get('AXPACE_TOKEN', '')
        if not self.token or '\n' in self.token or '\r' in self.token:
            raise HarnessError('Set AXPACE_TOKEN (an Axpace agent connection token) in the private process environment')
        self.opener = urllib.request.build_opener(NoRedirect())

    def request(self, method, path, payload=None):
        data = json.dumps(payload).encode() if payload is not None else None
        headers = {'Authorization': f'Bearer {self.token}', 'Accept': 'application/json', **({'Content-Type': 'application/json'} if data else {})}
        request = urllib.request.Request(self.url + '/api/v1/connector/harnesses' + path, data=data, headers=headers, method=method)
        try:
            with self.opener.open(request, timeout=60) as response: body = response.read()
        except urllib.error.HTTPError as exc:
            raise HarnessError(f'HTTP {exc.code}: ' + exc.read(4096).decode('utf-8', 'replace').replace(self.token, '[redacted]')) from None
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            suffix = ' The upload may have succeeded; run `list --mine` before publishing again.' if method != 'GET' else ''
            raise HarnessError(f'Transport error: {exc}.{suffix}') from None
        try: return json.loads(body)
        except ValueError: raise HarnessError('Server returned invalid JSON') from None


def summary(item):
    return {k: item.get(k) for k in ('id', 'title', 'summary', 'category', 'agent', 'visibility', 'tools', 'tags', 'creator_id')} | \
           {'version': (item.get('harness') or {}).get('version'), 'files': [f['path'] for f in (item.get('harness') or {}).get('files', [])]}


def publish(args):
    if not args.confirm: raise HarnessError('Show the user the pack report and visibility, then rerun with --confirm after they approve')
    payload, report = pack(args.folder)
    receipt = Path(args.folder).expanduser() / RECEIPT
    ident = args.id or (json.loads(receipt.read_text()).get('id') if receipt.is_file() and not args.new else None)
    payload['visibility'] = args.visibility
    saved = Client().request('PUT' if ident else 'POST', f'/{ident}' if ident else '', payload)
    receipt.write_text(json.dumps({'id': saved['id'], 'version': saved['harness']['version']}, indent=2) + '\n')
    return summary(saved) | {'warnings': saved.get('warnings', []), 'skipped': report['skipped']}


def fetch(args):
    out = Path(args.out).expanduser()
    if out.exists() and any(out.iterdir()): raise HarnessError(f'{out} must be empty or absent; fetch never overwrites files')
    item = Client().request('GET', f'/{args.id}')
    bundle = item.get('harness') or {}
    entries = [('HARNESS.md', bundle.get('document', ''))] + [(f['path'], f['text']) for f in bundle.get('files', [])]
    root = out.resolve()
    for name, text in entries:
        parts = PurePosixPath(name).parts
        target = (root / Path(*parts)).resolve()
        if name.startswith('/') or '..' in parts or root not in target.parents: raise HarnessError(f'Refusing unsafe path from server: {name}')
    out.mkdir(parents=True, exist_ok=True)
    for name, text in entries:
        target = root / Path(*PurePosixPath(name).parts)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text, encoding='utf-8')
    return summary(item) | {'directory': str(root)}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest='command', required=True)
    p = commands.add_parser('pack', help='Validate a bundle locally and list what would be uploaded'); p.add_argument('folder')
    p = commands.add_parser('publish', help='Upload a bundle (create, or new version when a receipt or --id exists)')
    p.add_argument('folder'); p.add_argument('--visibility', choices=['public', 'unlisted', 'private'], required=True)
    p.add_argument('--id', help='Existing harness ID to replace with a new version'); p.add_argument('--new', action='store_true', help='Ignore the saved receipt')
    p.add_argument('--confirm', action='store_true', help='The user approved this exact upload')
    p = commands.add_parser('list', help='List public harnesses, or your own with --mine'); p.add_argument('--mine', action='store_true')
    p = commands.add_parser('fetch', help='Download a harness into an empty directory for review'); p.add_argument('id'); p.add_argument('out')
    args = parser.parse_args(argv)
    try:
        if args.command == 'pack': result = pack(args.folder)[1]
        elif args.command == 'publish': result = publish(args)
        elif args.command == 'list': result = [summary(i) for i in Client().request('GET', '?mine=true' if args.mine else '')]
        else: result = fetch(args)
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return 0
    except (HarnessError, OSError, ValueError, KeyError) as exc:
        print(json.dumps({'error': str(exc)}, ensure_ascii=False), file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
