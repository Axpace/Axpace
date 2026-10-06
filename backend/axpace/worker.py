"""Durable DB queue; run separately with python -m axpace.worker."""
import asyncio
import hashlib
import json
import time
from contextlib import suppress
from datetime import datetime, timezone
from pathlib import PurePosixPath

from fastapi import HTTPException
from openai import APIStatusError

from . import config, db, service as svc, storage
from .openai_provider import OpenAIProvider, safe_error
from .security import decrypt, encrypt


def age(iso): return (datetime.now(timezone.utc)-datetime.fromisoformat(iso)).total_seconds()


def definite_failure(exc):
    return isinstance(exc, ValueError) or (isinstance(exc, APIStatusError) and 400 <= exc.status_code < 500 and exc.status_code not in (408, 409))


def provider_for(creator_id):
    with db.tx() as conn:
        rows = db.rows(conn, db.credentials, db.credentials.c.creator_id == creator_id)
    if not rows: raise ValueError('Creator API key is not configured')
    return OpenAIProvider(decrypt(rows[0]['cipher']))


def claim(run_id):
    """A renewable DB lease coordinates API actions and multiple workers."""
    with db.tx() as conn:
        run = db.one(conn, db.runs, run_id)
        db.lock_creator(conn, run['creator_id'])
        run = db.one(conn, db.runs, run_id)
        if run['data'].get('observer_until', 0) > time.time(): return None
        token = db.uid()
        run['data'] = {**run['data'], 'observer_token': token, 'observer_until': time.time()+120}
        db.change(conn, db.runs, run_id, data=run['data'])
        return run, token


def renew(run_id, token):
    with db.tx() as conn:
        run = db.one(conn, db.runs, run_id)
        db.lock_creator(conn, run['creator_id'])
        run = db.one(conn, db.runs, run_id)
        if run['data'].get('observer_token') != token: raise HTTPException(409, 'Agent operation is being reconciled')
        run['data'] = {**run['data'], 'observer_until': time.time()+120}
        db.change(conn, db.runs, run_id, data=run['data'])
        return run


def release(run_id, token):
    with db.tx() as conn:
        run = db.one(conn, db.runs, run_id)
        db.lock_creator(conn, run['creator_id'])
        run = db.one(conn, db.runs, run_id)
        if run['data'].get('observer_token') == token:
            data = {k:v for k,v in run['data'].items() if k not in ('observer_token', 'observer_until')}
            db.change(conn, db.runs, run_id, data=data)


def update_data(run_id, **changes):
    with db.tx() as conn:
        run = db.one(conn, db.runs, run_id)
        db.lock_creator(conn, run['creator_id'])
        run = db.one(conn, db.runs, run_id)
        db.change(conn, db.runs, run_id, data={**run['data'], **changes})


async def keep_lease(run_id, token):
    # One provider call may paginate or upload many files; keep its lease alive.
    while True:
        await asyncio.sleep(30)
        renew(run_id, token)


async def finish_lease(run_id, token, heartbeat):
    heartbeat.cancel()
    with suppress(asyncio.CancelledError): await heartbeat
    release(run_id, token)


async def launch(order):
    with db.tx() as conn:
        db.lock_creator(conn, order['creator_id'])
        order = db.one(conn, db.orders, order['id'])
        if order['status'] != 'queued': return
        try: run = svc.start_run(conn, order)
        except HTTPException as exc:
            if exc.status_code not in (409, 429): raise
            message = ('Waiting for a creator execution slot (maximum 2 concurrent runs). This order will start automatically when a slot is available.'
                if exc.status_code == 409 else
                'Waiting for the creator daily allowance (30 runs per day, resetting at 00:00 Asia/Seoul). This order remains queued.')
            if not db.rows(conn, db.events, db.events.c.order_id == order['id'],
                           db.events.c.kind == 'capacity_wait', db.events.c.text == message):
                svc.note(conn, order['id'], order['creator_id'], 'capacity_wait', message)
            return
        token = db.uid()
        run['data'] = {'observer_token': token, 'observer_until': time.time()+120}
        db.change(conn, db.runs, run['id'], data=run['data'])
        inputs = [db.one(conn, db.files, i) for i in order['input_file_ids']]
        revisions = [e['text'] for e in db.rows(conn, db.events, db.events.c.order_id == order['id'], db.events.c.kind == 'revise')]
        previous = db.rows(conn, db.deliveries, db.deliveries.c.order_id == order['id'])
    provider = None
    heartbeat = asyncio.create_task(keep_lease(run['id'], token))
    try:
        provider = provider_for(order['creator_id'])
        cfg = svc.execution(order)
        cfg['metadata'] = {**cfg.get('metadata', {}), 'axpace_run_id': run['id'], 'axpace_order_id': order['id']}
        prompt = order['brief']
        if previous: prompt += '\n\nPrior deliveries:\n'+'\n'.join(d['text'] for d in previous)
        if revisions: prompt += '\n\nRequested revisions:\n'+'\n'.join(revisions)
        attachments = [(f['id']+'-'+f['name'], storage.get(f['object_key'])) for f in inputs]
        result = await provider.create(cfg, prompt, files=attachments)
        with db.tx() as conn:
            db.lock_creator(conn, order['creator_id'])
            current = db.one(conn, db.runs, run['id'])
            current_order = db.one(conn, db.orders, order['id'])
            state = 'cancel_requested' if current_order['status'] == 'cancel_requested' else result['status']
            if current['status'] in svc.TERMINAL: state = current['status']
            db.change(conn, db.runs, run['id'], session_id=result['session_id'], status=state,
                data={**current['data'], 'turn_id': result.get('turn_id'), 'input_file_ids': result.get('input_file_ids', [])})
            if current['status'] not in svc.TERMINAL: svc.status(conn, current_order, state)
    except Exception as exc:
        definite = definite_failure(exc)
        with db.tx() as conn:
            db.lock_creator(conn, order['creator_id'])
            current = db.one(conn, db.runs, run['id'])
            current_order = db.one(conn, db.orders, order['id'])
            cancelling = current_order['status'] == 'cancel_requested'
            state = ('cancelled' if cancelling else 'failed') if definite else ('cancel_requested' if cancelling else 'unknown')
            db.change(conn, db.runs, run['id'], status=state, finished_at=db.now() if definite else None,
                data={**current['data'], 'error': safe_error(exc), 'input_file_ids': getattr(exc, 'axpace_input_file_ids', [])})
            svc.status(conn, current_order, state)
    finally:
        await finish_lease(run['id'], token, heartbeat)
        if provider: await provider.close()


async def cleanup(run, provider):
    claimed = claim(run['id'])
    if not claimed: return
    run, token = claimed
    heartbeat = asyncio.create_task(keep_lease(run['id'], token))
    try:
        if run['data'].get('cleaned_up'): return
        if run['session_id'] and not run['data'].get('session_deleted'):
            try: await provider.delete_session(run['session_id'])
            except APIStatusError as exc:
                if exc.status_code != 404: raise
            update_data(run['id'], session_deleted=True)
        remaining = list(run['data'].get('input_file_ids', []))
        for file_id in list(remaining):
            renew(run['id'], token)
            try: await provider.cleanup_input_files([file_id])
            except APIStatusError as exc:
                if exc.status_code != 404: raise
            remaining.remove(file_id)
            update_data(run['id'], input_file_ids=remaining)
        update_data(run['id'], cleaned_up=True, cleanup_error=None)
    except Exception as exc:
        update_data(run['id'], cleanup_error=safe_error(exc))
    finally:
        await finish_lease(run['id'], token, heartbeat)


async def send_pending(run, provider, token):
    run = renew(run['id'], token)
    pending = run['data'].get('pending_submission')
    if not pending: return
    with db.tx() as conn:
        if db.one(conn, db.orders, run['order_id'])['status'] == 'cancel_requested': return
    try:
        event = json.loads(decrypt(pending['event_cipher']))
        await provider.submit_action(run['session_id'], event, idempotency_key=pending['key'])
    except Exception as exc:
        if definite_failure(exc):
            journal = dict(run['data'].get('submissions', {}))
            journal[pending['id']] = {'digest': pending['digest'], 'state': 'rejected'}
            update_data(run['id'], pending_submission=None, submissions=journal,
                        after_turn_id=pending.get('previous_after_turn_id'), error=safe_error(exc))
        raise
    with db.tx() as conn:
        db.lock_creator(conn, run['creator_id'])
        latest = db.one(conn, db.runs, run['id'])
        order = db.one(conn, db.orders, run['order_id'])
        journal = dict(latest['data'].get('submissions', {}))
        journal[pending['id']] = {'digest': pending['digest'], 'state': 'sent'}
        state = 'cancel_requested' if order['status'] == 'cancel_requested' else 'running'
        db.change(conn, db.runs, run['id'], status=state,
                  data={**latest['data'], 'pending_submission': None, 'submissions': journal, 'actions': [], 'error': None})
        svc.status(conn, order, state)
        svc.note(conn, order['id'], run['creator_id'], pending['action'])


async def remote_action(run, provider, body):
    if not body.submission_id or len(body.submission_id) < 8:
        raise HTTPException(422, 'A stable submission_id of at least 8 characters is required')
    claimed = claim(run['id'])
    if not claimed: raise HTTPException(409, 'Agent operation is being reconciled; retry with the same submission_id')
    run, token = claimed
    heartbeat = asyncio.create_task(keep_lease(run['id'], token))
    try:
        if run['status'] not in svc.ACTIVE or run['status'] == 'cancel_requested':
            raise HTTPException(409, 'No session accepting agent input')
        if body.action == 'input':
            if not body.text.strip(): raise HTTPException(422, 'Agent input cannot be empty')
            event = {'type': 'agent.session.input.message', 'input': [{'role': 'user', 'content': [{'type': 'input_text', 'text': body.text}]}]}
        elif body.action == 'tool_result':
            event = {'type': 'agent.session.input.tool_result', 'turn_id': body.turn_id, 'call_id': body.call_id, 'success': True, 'output': body.text}
        elif body.action == 'approval':
            event = body.event
            if not event or event.get('type') != 'agent.session.input.computer_use_approval_request_result':
                raise HTTPException(422, 'A computer-use approval response is required')
        else: raise HTTPException(422, 'Unsupported remote action')
        digest = hashlib.sha256(json.dumps(event, sort_keys=True).encode()).hexdigest()
        sent = run['data'].get('submissions', {}).get(body.submission_id)
        pending = run['data'].get('pending_submission')
        if sent:
            if sent['digest'] != digest: raise HTTPException(409, 'submission_id reused with different input')
            if sent['state'] == 'rejected': raise HTTPException(409, 'Submission was rejected; correct it and use a new submission_id')
            return
        if pending:
            if pending['id'] != body.submission_id or pending['digest'] != digest:
                raise HTTPException(409, 'Another submission has an unknown outcome; reconcile it first')
        else:
            observed = await provider.inspect(run['session_id'], after_turn_id=run['data'].get('after_turn_id'))
            actions = observed.get('actions', [])
            if body.action == 'tool_result' and not any(a.get('type') == 'function_call' and a.get('call_id') == body.call_id and a.get('turn_id') == body.turn_id for a in actions):
                raise HTTPException(422, 'Tool result does not match a pending call')
            if body.action == 'approval' and not any(a.get('type') == 'computer_use_approval_request' and a.get('request_id') == event.get('request_id') for a in actions):
                raise HTTPException(422, 'Approval does not match a pending request')
            after_turn_id = run['data'].get('after_turn_id')
            if body.action == 'input' and observed['status'] in ('completed', 'failed', 'cancelled'):
                after_turn_id = observed.get('turn_id')
            pending = {'id': body.submission_id, 'digest': digest, 'key': hashlib.sha256((run['id']+body.submission_id).encode()).hexdigest(),
                       'event_cipher': encrypt(json.dumps(event)), 'action': body.action,
                       'previous_after_turn_id': run['data'].get('after_turn_id')}
            renew(run['id'], token)
            update_data(run['id'], pending_submission=pending, after_turn_id=after_turn_id)
        await send_pending(run, provider, token)
    finally:
        await finish_lease(run['id'], token, heartbeat)


async def reconcile(run, provider):
    claimed = claim(run['id'])
    if not claimed: return
    run, token = claimed
    heartbeat = asyncio.create_task(keep_lease(run['id'], token))
    try:
        if run['status'] in svc.TERMINAL: return
        if not run['session_id']:
            found = await provider.find_session(run['id'])
            if not found:
                with db.tx() as conn:
                    db.lock_creator(conn, run['creator_id'])
                    order = db.one(conn, db.orders, run['order_id'])
                    state = 'cancel_requested' if order['status'] == 'cancel_requested' else 'unknown'
                    db.change(conn, db.runs, run['id'], status=state)
                    svc.status(conn, order, state)
                update_data(run['id'], error='Session creation outcome is unknown; no duplicate execution will be started.')
                return
            with db.tx() as conn: db.change(conn, db.runs, run['id'], session_id=found['session_id'])
            run['session_id'] = found['session_id']
        with db.tx() as conn: order = db.one(conn, db.orders, run['order_id'])
        if order['status'] == 'cancel_requested' and run['data'].get('pending_submission'):
            # A crash may leave input persisted but never sent. Do not replay it
            # after cancellation or wait forever for a turn that never existed.
            deleted = False
            try:
                await provider.delete_session(run['session_id'])
                deleted = True
            except APIStatusError as exc:
                deleted = exc.status_code == 404
            except Exception as exc:
                update_data(run['id'], cancel_error=safe_error(exc))
            if deleted:
                with db.tx() as conn:
                    db.lock_creator(conn, run['creator_id'])
                    latest = db.one(conn, db.runs, run['id'])
                    db.change(conn, db.runs, run['id'], status='cancelled', finished_at=db.now(),
                        data={**latest['data'], 'session_deleted': True, 'pending_submission': None})
                    svc.status(conn, db.one(conn, db.orders, run['order_id']), 'cancelled')
                return
        await send_pending(run, provider, token)
        run = renew(run['id'], token)
        with db.tx() as conn: order = db.one(conn, db.orders, run['order_id'])
        if order['status'] == 'cancel_requested':
            try: await provider.cancel(run['session_id'])
            except Exception as exc: update_data(run['id'], cancel_error=safe_error(exc))
            # Even failed cancellation requests must reconcile actual completion.
        result = await provider.inspect(run['session_id'], after_turn_id=run['data'].get('after_turn_id'))
        state = result['status']
        run = renew(run['id'], token)
        data = {**run['data'], 'turn_id': result.get('turn_id'), 'actions': result.get('actions', []),
                'environment': result.get('environment'), 'usage': result.get('usage')}
        if result.get('turn_id') and result['turn_id'] != data.get('after_turn_id'):
            data['after_turn_id'] = None
        with db.tx() as conn:
            db.lock_creator(conn, run['creator_id'])
            order = db.one(conn, db.orders, run['order_id'])
            cancelling = order['status'] == 'cancel_requested'
            if state not in ('completed', 'cancelled', 'failed'):
                state = 'cancel_requested' if cancelling else state
                db.change(conn, db.runs, run['id'], status=state, data=data)
                svc.status(conn, order, state)
                return
            if state == 'cancelled' or cancelling:
                db.change(conn, db.runs, run['id'], status='cancelled', finished_at=db.now(), data=data)
                svc.status(conn, order, 'cancelled'); svc.note(conn, order['id'], order['creator_id'], 'cancelled')
                return
            if state == 'failed':
                data['error'] = 'Agent turn failed. Inspect the session in your OpenAI project.'
                db.change(conn, db.runs, run['id'], status='failed', finished_at=db.now(), data=data)
                svc.status(conn, order, 'failed')
                return
            db.change(conn, db.runs, run['id'], data=data)
        saved = dict(data.get('saved_artifacts', {}))
        for artifact in result.get('artifacts', []):
            artifact_id = artifact['id']
            if artifact_id in saved: continue
            renew(run['id'], token)
            content = await provider.download_artifact(run['session_id'], artifact_id)
            if len(content) > config.MAX_FILE: raise ValueError('Result file exceeds the configured Axpace storage limit; remote output retained')
            name = PurePosixPath(artifact.get('path') or artifact.get('name') or artifact_id).name
            object_key = run['creator_id']+'/'+db.uid()
            storage.put(object_key, content)
            try:
                with db.tx() as conn:
                    db.lock_creator(conn, run['creator_id'])
                    f = db.add(conn, db.files, owner_id=run['creator_id'], order_id=run['order_id'], run_id=run['id'], name=name, object_key=object_key, size=len(content))
                    saved[artifact_id] = f['id']
                    latest = db.one(conn, db.runs, run['id'])
                    db.change(conn, db.runs, run['id'], data={**latest['data'], 'saved_artifacts': saved})
            except BaseException:
                storage.remove(object_key)
                raise
        with db.tx() as conn:
            db.lock_creator(conn, run['creator_id'])
            order = db.one(conn, db.orders, run['order_id'])
            if order['status'] == 'cancel_requested':
                db.change(conn, db.runs, run['id'], status='cancelled', finished_at=db.now())
                svc.status(conn, order, 'cancelled')
                return
            text = result.get('output_text', '')
            if not text.strip() and not saved:
                db.change(conn, db.runs, run['id'], status='failed', finished_at=db.now(), data={**data, 'error': 'Agent completed without a deliverable'})
                svc.status(conn, order, 'failed')
                return
            svc.status(conn, order, 'running')
            svc.deliver(conn, order, text, list(saved.values()), 'openai:'+run['id'], run['id'])
    finally:
        await finish_lease(run['id'], token, heartbeat)


async def tick():
    with db.tx() as conn: active = db.rows(conn, db.runs, db.runs.c.status.in_(svc.ACTIVE))
    for run in active:
        with db.tx() as conn:
            db.lock_creator(conn, run['creator_id'])
            run = db.one(conn, db.runs, run['id'])
            if run['status'] not in svc.ACTIVE: continue
            order = db.one(conn, db.orders, run['order_id'])
            if age(run['started_at']) >= 3600 and order['status'] != 'cancel_requested':
                db.change(conn, db.runs, run['id'], status='cancel_requested')
                svc.status(conn, order, 'cancel_requested'); run['status'] = 'cancel_requested'
            if run.get('connection_id'):
                if run['status'] != 'cancel_requested' and run.get('last_seen_at') and age(run['last_seen_at']) > 120:
                    db.change(conn, db.runs, run['id'], status='unknown', data={**run['data'], 'error': 'Connection heartbeat overdue; verify external execution'})
                    svc.status(conn, order, 'unknown')
                continue
        provider = None
        try:
            provider = provider_for(run['creator_id'])
            await reconcile(run, provider)
        except Exception as exc:
            update_data(run['id'], error=safe_error(exc))
        finally:
            if provider: await provider.close()
    with db.tx() as conn:
        ended = db.rows(conn, db.runs, db.runs.c.status.in_(svc.TERMINAL))
        pending = db.rows(conn, db.orders, db.orders.c.status == 'queued')
    for run in ended:
        if run['data'].get('cleaned_up') or not (run.get('session_id') or run['data'].get('input_file_ids')): continue
        provider = None
        try:
            provider = provider_for(run['creator_id']); await cleanup(run, provider)
        except Exception: pass
        finally:
            if provider: await provider.close()
    for order in sorted(pending, key=lambda o:o['created_at']):
        if order['product_snapshot']['execution_mode'] == 'openai': await launch(order)


async def main():
    if db.engine is None: raise RuntimeError('Configure a database before starting the worker')
    print('Axpace worker running; no API keys are read from the shell environment.')
    while True:
        try: await tick()
        except Exception as exc: print('Worker pass failed:', type(exc).__name__)
        await asyncio.sleep(3)


if __name__ == '__main__': asyncio.run(main())
