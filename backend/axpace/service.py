import json
from datetime import datetime, timedelta, timezone
from zoneinfo import ZoneInfo

from fastapi import HTTPException
from sqlalchemy import select, func

from . import db
from .security import decrypt

ACTIVE = ('starting','running','needs_input','cancel_requested','unknown')
TERMINAL = ('completed','cancelled','failed')

def expire_external_runs():
    now = datetime.now(timezone.utc)
    with db.tx() as conn:
        active = db.rows(conn, db.runs, db.runs.c.connection_id.is_not(None), db.runs.c.status.in_(ACTIVE))
        for candidate in active:
            db.lock_creator(conn, candidate['creator_id'])
            run = db.one(conn, db.runs, candidate['id'])
            if run['status'] not in ACTIVE or run['status'] == 'cancel_requested': continue
            order = db.one(conn, db.orders, run['order_id'])
            if (now - datetime.fromisoformat(run['started_at'])).total_seconds() >= 3600:
                db.change(conn, db.runs, run['id'], status='cancel_requested')
                status(conn, order, 'cancel_requested')
            elif run['last_seen_at'] and (now - datetime.fromisoformat(run['last_seen_at'])).total_seconds() > 120 and run['status'] != 'unknown':
                db.change(conn, db.runs, run['id'], status='unknown', data={**run['data'], 'error':'Connection heartbeat overdue; verify external execution'})
                status(conn, order, 'unknown')

def require(row):
    if not row: raise HTTPException(404, 'Not found')
    return row

def own(conn, table, ident, user_id):
    row = require(db.one(conn, table, ident))
    if row['creator_id'] != user_id: raise HTTPException(404, 'Not found')
    return row

def participant(conn, order_id, user_id):
    order = require(db.one(conn, db.orders, order_id))
    if user_id not in (order['buyer_id'], order['creator_id']): raise HTTPException(404, 'Not found')
    return order

def note(conn, order_id, actor, kind, text=''):
    db.add(conn, db.events, order_id=order_id, actor_id=actor, kind=kind, text=text)

def status(conn, order, value):
    db.change(conn, db.orders, order['id'], status=value, updated_at=db.now())
    order['status'] = value

def environment_view(row, user_id):
    data = db.flatten(row)
    cipher = data.pop('configuration_cipher',None)
    if cipher and row['creator_id'] == user_id:
        data['configuration'] = json.loads(decrypt(cipher))
    if row['creator_id'] != user_id:
        for name in ('tools','roles','steps','use_cases'):
            if name not in data.get('public_fields', []): data.pop(name, None)
    return data

def safe_order(conn, order, user_id, connector=False):
    value = {k:v for k,v in order.items() if k not in ('execution_cipher','idempotency_key')}
    owner = user_id == order['creator_id']
    value['runs'] = []
    for run in db.rows(conn, db.runs, db.runs.c.order_id==order['id']):
        clean = {k:v for k,v in run.items() if k not in ('lease_hash','lease_cipher','claim_id','data')}
        data = run.get('data', {})
        clean['progress'] = data.get('progress')
        clean['error'] = data.get('error') if owner else ('The creator needs to review this execution.' if data.get('error') else None)
        if owner:
            clean['actions'] = data.get('actions', [])
            clean['turn_id'] = data.get('turn_id')
            clean['usage'] = data.get('usage')
            clean['environment'] = data.get('environment')
        value['runs'].append(clean)
    deliveries = db.rows(conn, db.deliveries, db.deliveries.c.order_id==order['id'])
    value['deliveries'] = [d for d in deliveries if owner or d['published']]
    value['events'] = db.rows(conn, db.events, db.events.c.order_id==order['id'])
    all_files = db.rows(conn, db.files, db.files.c.order_id==order['id'])
    allowed = set(order['input_file_ids'] or [])
    for delivery in value['deliveries']: allowed.update(delivery['file_ids'] or [])
    value['files'] = [{k:v for k,v in f.items() if k!='object_key'} for f in all_files if owner or f['id'] in allowed]
    return value

def latest_run(conn, order_id):
    row = conn.execute(select(db.runs).where(db.runs.c.order_id==order_id).order_by(db.runs.c.created_at.desc())).mappings().first()
    return dict(row) if row else None

def eligible(conn, creator_id):
    db.lock_creator(conn, creator_id)
    count = conn.execute(select(func.count()).select_from(db.runs).where(db.runs.c.creator_id==creator_id, db.runs.c.status.in_(ACTIVE))).scalar()
    if count >= 2: raise HTTPException(409, 'Creator concurrency limit reached (2)')
    midnight = datetime.now(ZoneInfo('Asia/Seoul')).replace(hour=0,minute=0,second=0,microsecond=0).astimezone(timezone.utc).isoformat()
    count = conn.execute(select(func.count()).select_from(db.runs).where(db.runs.c.creator_id==creator_id, db.runs.c.started_at>=midnight)).scalar()
    if count >= 30: raise HTTPException(429, 'Creator daily execution limit reached (30, Asia/Seoul)')

def start_run(conn, order, **extra):
    eligible(conn, order['creator_id'])
    run = db.add(conn, db.runs, order_id=order['id'], creator_id=order['creator_id'], status='starting',
                 started_at=db.now(), data={}, **extra)
    status(conn, order, 'running')
    note(conn, order['id'], order['creator_id'], 'started')
    return run

def execution(order): return json.loads(decrypt(order['execution_cipher'])) if order.get('execution_cipher') else {}

def validate_files(conn, ids, user_id, order_id=None):
    for ident in ids:
        f = require(db.one(conn, db.files, ident))
        if f['owner_id']!=user_id or f['order_id'] not in (None,order_id):
            raise HTTPException(400, 'File does not belong to this user/order')

def deliver(conn, order, text, file_ids, submission_id, run_id=None):
    existing = db.rows(conn, db.deliveries, db.deliveries.c.submission_id==submission_id)
    if existing:
        row = existing[0]
        if row['order_id'] != order['id'] or row['text']!=text or row['file_ids']!=file_ids or row['run_id']!=run_id:
            raise HTTPException(409, 'Submission ID reused with different result')
        return row
    if order['status'] not in ('running','needs_input'):
        raise HTTPException(409, 'Order is not accepting results')
    if not text.strip() and not file_ids: raise HTTPException(422, 'A result or file is required')
    validate_files(conn, file_ids, order['creator_id'], order['id'])
    for file_id in file_ids:
        db.change(conn, db.files, file_id, order_id=order['id'], run_id=run_id)
    published = not order['product_snapshot']['review_required']
    result = db.add(conn, db.deliveries, order_id=order['id'],run_id=run_id,text=text,file_ids=file_ids,
                    published=published, submission_id=submission_id)
    if run_id: db.change(conn, db.runs, run_id,status='completed',finished_at=db.now())
    status(conn, order, 'delivered' if published else 'review')
    note(conn, order['id'],order['creator_id'],'delivered' if published else 'review_requested')
    return result

def can_download(conn, f, user_id):
    if f['owner_id']==user_id: return True
    if not f['order_id']: return False
    order = db.one(conn, db.orders, f['order_id'])
    if user_id==order['creator_id']: return True
    if user_id!=order['buyer_id']: return False
    if f['id'] in (order['input_file_ids'] or []): return True
    return any(f['id'] in d['file_ids'] for d in db.rows(conn,db.deliveries,db.deliveries.c.order_id==order['id'],db.deliveries.c.published==True))
