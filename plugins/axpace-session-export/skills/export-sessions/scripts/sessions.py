#!/usr/bin/env python3
"""Extract local Codex evidence, build an Axpace configuration, and publish it. Python 3.10+."""
import argparse
from collections import Counter
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request

LIMIT = 2 * 1024 * 1024
SECRET = re.compile(r'(?i)(?:sk-[\w-]{16,}|gh[pousr]_[\w]{20,}|Bearer\s+[^\s"\']+|eyJ[\w-]+\.[\w-]+\.[\w-]+)')
ASSIGNMENT = re.compile(r'(?i)((?:[\w-]*(?:token|password|secret|api[_-]?key)|authorization)\s*[=:]\s*)[^\s,;]+')
SKILL = re.compile(r'([^\s"\'`<>]+/SKILL\.md)')
NESTED = re.compile(r'\btools\.([A-Za-z_][\w]*)\s*\(')


def clean(text):
    text = SECRET.sub('[REDACTED]', str(text))
    return ASSIGNMENT.sub(r'\1[REDACTED]', text).replace(str(Path.home()), '~')


def scrub(value):
    if isinstance(value, dict):
        return {k: '[REDACTED]' if re.fullmatch(r'(?i)(.*api[_-]?key|.*password|.*secret|access_token|refresh_token|authorization|cookie|credentials|env|headers)', k) else scrub(v) for k, v in value.items()}
    if isinstance(value, list):
        return [scrub(v) for v in value]
    return clean(value) if isinstance(value, str) else value


def write(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'w') as stream:
            stream.write(value if isinstance(value, str) else json.dumps(value, ensure_ascii=False, indent=2, allow_nan=False))
        os.replace(temporary, path)
    finally:
        Path(temporary).unlink(missing_ok=True)


def git(path, *args):
    try:
        result = subprocess.run(['git', '-C', str(path), *args], capture_output=True, text=True, timeout=5)
        return result.stdout.strip() if result.returncode == 0 else ''
    except (OSError, subprocess.TimeoutExpired):
        return ''


def project_paths(path):
    path = Path(path).resolve()
    root = Path(git(path, 'rev-parse', '--show-toplevel') or path)
    roots = [root]
    for line in git(root, 'worktree', 'list', '--porcelain').splitlines():
        if line.startswith('worktree '):
            roots.append(Path(line[9:]).resolve())
    return root, set(roots)


def inside(cwd, roots):
    if not cwd:
        return False
    p = Path(cwd).resolve()
    return any(p == root or root in p.parents for root in roots)


def records(path, warnings):
    with path.open(encoding='utf-8', errors='replace') as stream:
        for line, raw in enumerate(stream, 1):
            try:
                event = json.loads(raw)
                if not isinstance(event, dict) or not isinstance(event.get('payload'), dict):
                    raise ValueError()
                yield line, event
            except ValueError:
                warnings.append(f'{path.name}:{line}: invalid/incomplete record skipped')


def content(item):
    value = item.get('content', [])
    if isinstance(value, str):
        return value
    return '\n'.join(x.get('text', '') for x in value if isinstance(x, dict))


def request_text(text):
    for tag in ('environment_context', 'in-app-browser-context', 'external_codex_apps_open_page', 'recommended_plugins', 'skills_instructions'):
        text = re.sub(r'<'+tag+r'\b[^>]*>.*?</'+tag+'>', '', text, flags=re.S)
    return clean(text).strip()


def add_request(task, text):
    text = request_text(text)
    if text and text not in task['request']:
        task['request'] = (task['request'] + '\n' + text).strip()[:2000]


def command_text(command):
    if isinstance(command, list):
        return command[-1] if len(command) >= 3 and command[-2] in ('-c', '-lc') else shlex.join(command)
    return str(command or '')


def call_detail(item):
    """Only extract allowlisted metadata; never export raw args, output or reasoning."""
    kind = item.get('type', '')
    if kind == 'CommandExecution':
        cmd = command_text(item.get('command'))
        # ponytail: command prefixes are heuristic; retain evidence rather than interpreting shell code.
        first = cmd.strip().splitlines()[0] if cmd.strip() else ''
        try:
            words = shlex.split(first)
        except ValueError:
            words = []
        prefix = ' '.join(words[:2]) if words and words[0] in ('git', 'npm', 'uv', 'python', 'python3', 'npx') else (words[0] if words else 'unknown')
        # Only plain read-command arguments prove a read. Paths inside heredocs/test data do not.
        plain = len(cmd.strip().splitlines()) == 1 and not any(c in cmd for c in ';|&<>`$')
        skills = [w for w in words[1:] if SKILL.fullmatch(w)] if plain and words and words[0] in ('cat', 'sed', 'head') and item.get('exit_code') == 0 else []
        return {'tool': 'terminal', 'command': clean(prefix), 'exit_code': item.get('exit_code'), 'skills_read': list(dict.fromkeys(map(clean, skills)))}
    if kind == 'McpToolCall':
        result = item.get('result') or {}
        return {'tool': str(item.get('server', '')) + '.' + str(item.get('tool', '')), 'plugin': item.get('appName'),
                'is_error': result.get('isError') if isinstance(result, dict) else None}
    if kind == 'Extension':
        return {'tool': item.get('kind', 'extension')}
    if kind == 'SubAgentActivity':
        return {'tool': 'subagent', 'activity': item.get('kind'), 'agent_id': item.get('agent_thread_id')}
    if kind in ('FileChange', 'ImageView'):
        return {'tool': {'FileChange': 'file_edit', 'ImageView': 'image_view'}[kind]}
    return None


def extract(project, home, archived=False, days=None, exclude_session=None):
    root, roots = project_paths(project)
    warnings, selected = [], []
    cutoff = datetime.now(timezone.utc) - timedelta(days=days) if days else None
    for folder in ['sessions'] + (['archived_sessions'] if archived else []):
        for path in sorted((home / folder).rglob('*.jsonl')):
            try:
                with path.open() as stream:
                    meta = json.loads(stream.readline()).get('payload', {})
                if not inside(meta.get('cwd'), roots) or meta.get('id', meta.get('session_id')) == exclude_session:
                    continue
                selected.append((path, meta))
            except (ValueError, OSError, AttributeError):
                warnings.append(f'{path.name}: unreadable session metadata')
    sessions, calls_seen = [], set()
    for path, meta in selected:
        sid = meta.get('id') or meta.get('session_id') or path.stem
        turns, current, model, effort = {}, None, None, None
        inherited = bool(meta.get('parent_thread_id') or meta.get('forked_from_id'))
        session = {'id': sid, 'source': clean(path), 'cwd': clean(meta.get('cwd')), 'parent_session_id': meta.get('parent_thread_id') or meta.get('forked_from_id'), 'tasks': []}
        def task(tid):
            if tid not in turns:
                turns[tid] = {'id': f'{sid}:{tid}', 'model': model, 'reasoning_effort': effort,
                              'request': '', 'outcome': '', 'status': 'unknown', 'calls': [], 'evidence': []}
            return turns[tid]
        raw_calls, outputs, completed_ids = [], {}, set()
        for line, event in records(path, warnings):
            payload = event['payload']; typ = event.get('type'); kind = payload.get('type')
            stamp = event.get('timestamp')
            # Replayed history predates this session's creation; do not attribute it to a child/fork.
            if stamp and meta.get('timestamp'):
                try:
                    if datetime.fromisoformat(stamp.replace('Z', '+00:00')) < datetime.fromisoformat(meta['timestamp'].replace('Z', '+00:00')):
                        continue
                except (ValueError, TypeError):
                    pass
            if cutoff and stamp:
                try:
                    if datetime.fromisoformat(stamp.replace('Z', '+00:00')) < cutoff:
                        continue
                except (ValueError, TypeError):
                    warnings.append(f'{path.name}:{line}: invalid timestamp')
                    continue
            if kind == 'task_started' and (meta.get('parent_thread_id') or meta.get('forked_from_id')):
                started = payload.get('started_at')
                try:
                    inherited = isinstance(started, (int, float)) and started < int(datetime.fromisoformat(meta['timestamp'].replace('Z', '+00:00')).timestamp())
                except (ValueError, KeyError, TypeError):
                    inherited = True
            if inherited:
                continue
            ev = {'session_id': sid, 'line': line, 'timestamp': stamp}
            if typ == 'turn_context':
                current = payload.get('turn_id') or current or 'unknown'
                model, effort = payload.get('model'), payload.get('effort')
                t = task(current); t.update(model=model, reasoning_effort=effort)
                t['evidence'].append(ev)
            elif typ == 'event_msg' and kind == 'task_started':
                current = payload.get('turn_id') or f'line-{line}'
                task(current)['evidence'].append(ev)
            elif typ == 'event_msg' and kind in ('task_complete', 'turn_aborted'):
                task(payload.get('turn_id') or current or 'unknown')['status'] = kind
            elif typ == 'event_msg' and kind == 'item_completed':
                # Inherited parent snapshots can be replayed in a child rollout.
                if payload.get('thread_id') and payload['thread_id'] != sid:
                    continue
                t = task(payload.get('turn_id') or current or 'unknown')
                item = payload.get('item', {}); itype = item.get('type')
                ident = item.get('id')
                if ident:
                    completed_ids.add(ident)
                if itype in ('UserMessage', 'AgentMessage'):
                    if itype == 'UserMessage':
                        add_request(t, content(item))
                    elif item.get('phase') == 'final_answer':
                        t['outcome'] = clean(content(item))[:2000]
                    continue
                detail = call_detail(item)
                if detail and (not ident or ident not in calls_seen):
                    if ident:
                        calls_seen.add(ident)
                    t['calls'].append({**detail, 'id': ident or f'{sid}:{line}', 'status': item.get('status', 'recorded'), 'evidence': ev})
            elif typ == 'response_item':
                t = task(current or 'unknown')
                if kind in ('function_call', 'custom_tool_call'):
                    raw_calls.append((t, payload, ev))
                elif kind in ('function_call_output', 'custom_tool_call_output'):
                    outputs[payload.get('call_id')] = payload.get('output')
                elif kind == 'message' and payload.get('role') in ('user', 'assistant'):
                    text = content(payload)
                    if payload.get('role') == 'user' and not text.lstrip().startswith(('<environment_context>', '<external_codex_apps_open_page>')):
                        add_request(t, text)
                    elif payload.get('role') == 'assistant' and payload.get('phase') == 'final_answer':
                        t['outcome'] = clean(text)[:2000]
        for t, payload, ev in raw_calls:
            ident = payload.get('call_id') or payload.get('id') or f"{sid}:{ev['line']}"
            if ident in calls_seen or payload.get('id') in completed_ids or ident in completed_ids:
                continue
            calls_seen.add(ident)
            name = '.'.join(filter(None, [payload.get('namespace'), payload.get('name')]))
            raw = payload.get('input') or payload.get('arguments') or ''
            if not isinstance(raw, str):
                raw = json.dumps(raw)
            nested = list(dict.fromkeys(NESTED.findall(raw)))
            call = {'id': ident, 'tool': name, 'status': 'returned' if ident in outputs else 'unconfirmed', 'evidence': ev}
            if name.split('.')[-1] == 'exec':
                call.update(nested_tool_candidates=nested, count_kind='wrapper')
            try:
                args = json.loads(raw)
            except ValueError:
                args = {}
            if isinstance(args, dict) and name.split('.')[-1] in ('spawn_agent', 'followup_task'):
                call['delegation'] = {k: clean(args[k]) for k in ('task_name', 'target', 'model', 'reasoning_effort') if k in args}
            if isinstance(args, dict) and name.split('.')[-1] in ('exec_command', 'shell_command', 'shell'):
                output = str(outputs.get(ident, ''))
                match = re.search(r'(?:exit_code[\"\s:]+|Process exited with code )(\d+)', output)
                call.update(call_detail({'type': 'CommandExecution', 'command': args.get('cmd', args.get('command', '')),
                                         'exit_code': int(match[1]) if match else None}))
            t['calls'].append(call)
        for t in turns.values():
            t['calls'].sort(key=lambda c: c['evidence']['line'])
            if t['request'] or t['calls']:
                session['tasks'].append(t)
        if session['tasks']:
            sessions.append(session)
    counts = Counter(c['tool'] for s in sessions for t in s['tasks'] for c in t['calls'] if c.get('count_kind') != 'wrapper')
    return {'schema_version': 1, 'project': root.name, 'project_root': clean(root), 'sessions': sessions,
            'coverage': {'session_files': len(selected), 'included_sessions': len(sessions), 'include_archived': archived,
                         'days': days, 'worktrees': sorted(map(clean, roots)), 'warnings': warnings,
                         'limitations': ['Local logs only; unavailable/deleted/cloud history is not included.',
                                         'Requests/outcomes are excerpts (2000 characters); raw outputs and reasoning are excluded.',
                                         'Nested tool candidates are references in code, not verified executions.',
                                         'Reading SKILL.md proves a read, not that every instruction was applied.',
                                         'Public title and summary remain visible even with public_fields empty.']},
            'tool_counts': dict(counts)}


def validate_workflow(workflow, evidence):
    if not isinstance(workflow, dict) or not isinstance(workflow.get('steps'), list) or not workflow['steps']:
        raise ValueError('Workflow requires a nonempty steps list')
    tasks = {t['id']: t for s in evidence['sessions'] for t in s['tasks']}
    ids = [s.get('id') for s in workflow['steps'] if isinstance(s, dict)]
    if len(ids) != len(workflow['steps']) or not all(isinstance(x, str) and x for x in ids) or len(set(ids)) != len(ids):
        raise ValueError('Step IDs must be unique nonempty strings')
    for step in workflow['steps']:
        if not isinstance(step.get('title'), str) or not step['title'].strip():
            raise ValueError('Each step needs a title')
        refs = step.get('task_ids')
        if not isinstance(refs, list) or not refs or any(not isinstance(r, str) or r not in tasks for r in refs):
            raise ValueError('Each step must cite existing task_ids')
        if step.get('basis') not in ('observed', 'inferred'):
            raise ValueError('Step basis must be observed or inferred')
        for field in ('inputs', 'outputs', 'completion', 'condition', 'retry', 'changes_from_observed'):
            if not isinstance(step.get(field), str):
                raise ValueError(f'Step requires string {field}; use unknown when not recorded')
        parents = step.get('depends_on', [])
        if not isinstance(parents, list) or any(p not in ids or p == step['id'] for p in parents):
            raise ValueError('Invalid depends_on reference')
        # Derive actual models/tools from evidence, never from a suggested model.
        selected = [tasks[r] for r in refs]
        step['observed_models'] = list({json.dumps({'model': t['model'], 'reasoning_effort': t['reasoning_effort']}, sort_keys=True):
                                       {'model': t['model'], 'reasoning_effort': t['reasoning_effort']} for t in selected}.values())
        step['observed_tools'] = sorted({c['tool'] for t in selected for c in t['calls'] if c.get('count_kind') != 'wrapper'})
        step['observed_plugins'] = sorted({c['plugin'] for t in selected for c in t['calls'] if c.get('plugin')})
        step['skills_read'] = sorted({s for t in selected for c in t['calls'] for s in c.get('skills_read', [])})
    visited, active = set(), set()
    def visit(ident):
        if ident in active:
            raise ValueError('Workflow dependencies contain a cycle; describe retries in retry')
        if ident in visited:
            return
        active.add(ident)
        for parent in next(s for s in workflow['steps'] if s['id'] == ident).get('depends_on', []):
            visit(parent)
        active.remove(ident); visited.add(ident)
    for ident in ids:
        visit(ident)
    return workflow


def build(evidence, workflow):
    workflow = validate_workflow(workflow, evidence)
    if not evidence['sessions']:
        raise ValueError('No project sessions found')
    tools = sorted(evidence['tool_counts'])
    calls = [c for s in evidence['sessions'] for t in s['tasks'] for c in t['calls']]
    skills = sorted({v for c in calls for v in c.get('skills_read', [])})
    plugins = sorted({c['plugin'] for c in calls if c.get('plugin')})
    # Import envelope matches Axpace imports.preview; descriptive metadata is not an executable Agents API config.
    config = {'agent': {'name': 'Codex project workflow', 'description': 'Session-derived workflow; review before reuse.',
                        'tools': [{'name': t} for t in tools], 'skills': [{'name': s} for s in skills]},
              'environment': {'plugins': [{'name': p} for p in plugins]},
              'axpace_session_export': {'executable': False, 'evidence': evidence, 'workflow': workflow}}
    private = {'provider': 'openai', 'documents': [{'source': 'config.json', 'config': config}], 'skills': []}
    payload = {'title': 'Codex project workflow', 'summary': 'Session-derived workflow; review before reuse.',
               'category': 'Development', 'tools': (tools + skills + plugins)[:40], 'roles': [],
               'steps': [s['title'] for s in workflow['steps']][:40], 'use_cases': [], 'public_fields': [], 'configuration': private}
    if len(json.dumps(private, ensure_ascii=True).encode()) > LIMIT:
        raise ValueError('Configuration exceeds Axpace 2 MiB limit; extract a shorter --days range')
    return config, payload


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def publish(payload, state_path):
    url = os.environ.get('AXPACE_URL', '').rstrip('/')
    parsed = urllib.parse.urlsplit(url)
    if not parsed.hostname or parsed.username or parsed.password or parsed.query or parsed.fragment or parsed.path not in ('', '/'):
        raise ValueError('AXPACE_URL must be an origin without credentials, path, query or fragment')
    if parsed.scheme != 'https' and not (parsed.scheme == 'http' and parsed.hostname in ('localhost', '127.0.0.1', '::1')):
        raise ValueError('Use HTTPS or loopback HTTP')
    token = os.environ.get('AXPACE_ACCESS_TOKEN', '')
    if not token or '\n' in token or '\r' in token:
        raise ValueError('Set AXPACE_ACCESS_TOKEN to an Axpace user access token (not AXPACE_TOKEN)')
    opener = urllib.request.build_opener(NoRedirect())
    def request(method, path, value=None):
        req = urllib.request.Request(url + '/api/v1' + path, method=method,
                                     data=json.dumps(value).encode() if value is not None else None,
                                     headers={'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
        try:
            with opener.open(req, timeout=30) as response:
                return json.load(response)
        except urllib.error.HTTPError as exc:
            raise ValueError(f'Axpace HTTP {exc.code}; no automatic write retry') from None
        except (OSError, ValueError) as exc:
            raise ValueError('Axpace request failed; reconcile saved publication state before retrying') from None
    # Run server validation/redaction before saving. Public fields remain empty.
    preview = request('POST', '/configuration-imports/preview', {'provider': 'openai', 'documents': [
        {'name': 'config.json', 'text': json.dumps(payload['configuration']['documents'][0]['config'])}]})
    payload = dict(payload, configuration=preview['configuration'])
    digest = hashlib.sha256(json.dumps(payload, sort_keys=True).encode()).hexdigest()
    me = request('GET', '/me')
    state_path = Path(state_path)
    state = json.loads(state_path.read_text()) if state_path.exists() else {}
    if state and (state.get('digest') != digest or state.get('url') != url or state.get('user_id') != me['id']):
        raise ValueError('Receipt belongs to a different payload, server or account; use a new receipt file')
    if state and not state.get('id'):
        raise ValueError('Previous publication outcome is uncertain; inspect Axpace before retrying')
    if not state:
        state = {'url': url, 'user_id': me['id'], 'digest': digest, 'status': 'pending'}
        write(state_path, state)
        created = request('POST', '/environments', payload)
        state.update(id=created['id'], status='created')
        write(state_path, state)
    saved = request('GET', '/environments/' + urllib.parse.quote(state['id'], safe=''))
    if any(saved.get(k) != v for k, v in payload.items()):
        raise ValueError('Created configuration differs on readback; receipt preserved')
    state['status'] = 'verified'; write(state_path, state)
    return {'id': state['id'], 'status': state['status']}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='command', required=True)
    p = commands.add_parser('extract')
    p.add_argument('--project', default=os.getcwd()); p.add_argument('--codex-home', default=os.environ.get('CODEX_HOME', str(Path.home()/'.codex')))
    p.add_argument('--include-archived', action='store_true'); p.add_argument('--days', type=int)
    p.add_argument('--exclude-session', default=os.environ.get('CODEX_THREAD_ID')); p.add_argument('--out', required=True)
    p = commands.add_parser('build'); p.add_argument('--evidence', required=True); p.add_argument('--workflow', required=True); p.add_argument('--out', required=True)
    p = commands.add_parser('publish'); p.add_argument('--payload', required=True); p.add_argument('--receipt', required=True)
    args = parser.parse_args()
    try:
        if args.command == 'extract':
            if args.days is not None and args.days <= 0:
                raise ValueError('--days must be positive')
            result = extract(args.project, Path(args.codex_home).expanduser(), args.include_archived, args.days, args.exclude_session)
            write(args.out, scrub(result))
            print(json.dumps({'evidence': args.out, 'sessions': len(result['sessions']), 'warnings': len(result['coverage']['warnings'])}))
        elif args.command == 'build':
            evidence = json.loads(Path(args.evidence).read_text()); workflow = json.loads(Path(args.workflow).read_text())
            # Redact again after model-authored workflow text is added.
            evidence = scrub(evidence)
            workflow = scrub(workflow)
            config, payload = build(evidence, workflow)
            out = Path(args.out)
            write(out/'config.json', config); write(out/'axpace-environment.json', payload)
            write(out/'report.md', '# ' + evidence['project'] + '\n\nCoverage: ' + json.dumps(evidence['coverage'], ensure_ascii=False) + '\n\n' + '\n\n'.join(
                f"## {s['title']}\n\n{s['basis']} · {', '.join(s['task_ids'])}\n\nModels: {json.dumps(s['observed_models'])}\n\nTools: {', '.join(s['observed_tools'])}\n\nPlugins: {', '.join(s['observed_plugins'])}\n\nSkills read: {', '.join(s['skills_read'])}\n\nInputs: {s['inputs']}\n\nOutputs: {s['outputs']}\n\nCompletion: {s['completion']}\n\nDependencies: {', '.join(s.get('depends_on', []))}\n\nCondition: {s['condition']}\n\nRetry: {s['retry']}\n\nChanges: {s['changes_from_observed']}" for s in workflow['steps']))
            print(json.dumps({'directory': str(out), 'steps': len(workflow['steps'])}))
        else:
            print(json.dumps(publish(json.loads(Path(args.payload).read_text()), args.receipt)))
        return 0
    except (OSError, ValueError, KeyError, TypeError, RecursionError) as exc:
        print(json.dumps({'error': clean(str(exc))}), file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
