import json

from fastapi import HTTPException

from . import db
from .security import decrypt

def require(row):
    if not row: raise HTTPException(404, 'Not found')
    return row

def own(conn, table, ident, user_id):
    row = require(db.one(conn, table, ident))
    if row['creator_id'] != user_id: raise HTTPException(404, 'Not found')
    return row

def visible(row, user_id, listed=False):
    """Owners see everything; listings show public harnesses; direct links also open unlisted ones."""
    if row['creator_id'] == user_id: return True
    value = row['data'].get('visibility', 'public')
    return value == 'public' if listed else value in ('public', 'unlisted')

def harness_bundle(row):
    cipher = row['data'].get('harness_cipher')
    if not cipher: return None
    return json.loads(decrypt(cipher)) | {k: row['data'].get('harness', {}).get(k) for k in ('version', 'updated_at')}

def environment_view(row, user_id, include_harness=False):
    data = db.flatten(row)
    data.setdefault('visibility', 'public')
    cipher = data.pop('configuration_cipher',None)
    data.pop('harness_cipher', None)
    if include_harness and visible(row, user_id):
        bundle = harness_bundle(row)
        if bundle: data['harness'] = data.get('harness', {}) | bundle
    if cipher and row['creator_id'] == user_id:
        data['configuration'] = json.loads(decrypt(cipher))
    if row['creator_id'] != user_id:
        for name in ('tools','roles','steps','use_cases'):
            if name not in data.get('public_fields', []): data.pop(name, None)
    return data
