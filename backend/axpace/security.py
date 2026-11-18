import hashlib
import hmac
import secrets
import time

import httpx
from fastapi import Depends, HTTPException, Request
from fastapi.security import HTTPBearer
from sqlalchemy import select
from sqlalchemy.exc import IntegrityError
from uuid import UUID

from . import config, db


def digest(value): return hashlib.sha256(value.encode()).hexdigest()

def password_hash(password):
    salt = secrets.token_bytes(16)
    value = hashlib.scrypt(password.encode(), salt=salt, n=16384, r=8, p=1)
    return salt.hex() + ':' + value.hex()

def password_matches(password, encoded):
    try:
        salt, expected = encoded.split(':')
        actual = hashlib.scrypt(password.encode(), salt=bytes.fromhex(salt), n=16384, r=8, p=1).hex()
        return hmac.compare_digest(expected, actual)
    except (ValueError, AttributeError): return False

def public_profile(row, private=False):
    return {k:row.get(k) for k in ('id','display_name','bio','created_at') + (('email',) if private else ())}

def bearer(request):
    scheme, _, token = request.headers.get('authorization', '').partition(' ')
    if scheme.lower() != 'bearer' or not token: raise HTTPException(401, 'Authentication required')
    return token

def issue_session(conn, user_id):
    access, refresh = secrets.token_urlsafe(32), secrets.token_urlsafe(48)
    conn.execute(db.sessions.insert().values(id=db.uid(), user_id=user_id, token_hash=digest(access),
        refresh_hash=digest(refresh), expires_at=time.time()+900, refresh_expires_at=time.time()+86400))
    return access, refresh

def supabase_auth(path, data=None, token=None, method=None, hide_existing=False):
    headers = {'apikey':config.SUPABASE_KEY}
    if token: headers['Authorization'] = f'Bearer {token}'
    try:
        with httpx.Client(timeout=20) as client:
            r = client.request(method or ('POST' if data is not None else 'GET'), config.SUPABASE_URL+'/auth/v1/'+path,
                               headers=headers, json=data)
        if r.status_code >= 400:
            if r.status_code >= 500: raise HTTPException(503, 'Authentication service unavailable')
            if hide_existing:
                try: code = r.json().get('error_code')
                except (ValueError, AttributeError): code = None
                if code in ('user_already_exists', 'email_exists'): return {}
            if r.status_code == 429: raise HTTPException(429, 'Too many attempts; try again later')
            if method == 'PUT': raise HTTPException(400, 'Password update failed. Use a different password with at least 12 characters, or request a new link.')
            raise HTTPException(401, 'Authentication failed. The link may be expired or already used.')
        return r.json() if r.content else {}
    except httpx.HTTPError: raise HTTPException(503, 'Authentication service unavailable')

def ensure_profile(conn, user_info):
    if not user_info.get('email_confirmed_at') or user_info.get('is_anonymous'):
        raise HTTPException(403, 'Verify your email before signing in')
    try:
        ident = str(UUID(user_info['id']))
        email = user_info['email'].strip().lower()
        if not email or len(email) > 320: raise ValueError()
    except (KeyError, ValueError, TypeError, AttributeError):
        raise HTTPException(401, 'Invalid authenticated user')
    user = db.one(conn, db.profiles, ident)
    if user: return user
    metadata = user_info.get('user_metadata') or {}
    name = metadata.get('display_name') if isinstance(metadata, dict) else None
    name = name.strip()[:100] if isinstance(name, str) else ''
    try:
        with conn.begin_nested():
            db.add(conn, db.profiles, id=ident, email=email,
                   display_name=name or 'Axpace member', bio='', password_hash=None)
    except IntegrityError:
        # Only an identical Auth UUID can reuse a profile; email alone never links accounts.
        if not db.one(conn, db.profiles, ident):
            raise HTTPException(409, 'Account profile needs support')
    return db.one(conn, db.profiles, ident)

def current_user(request: Request, _credential=Depends(HTTPBearer(auto_error=False,scheme_name='UserAccessToken'))):
    token = bearer(request)
    if not db.engine: raise HTTPException(503, 'Configure Axpace first')
    with db.tx() as conn:
        if config.MODE == 'local':
            session = conn.execute(select(db.sessions).where(db.sessions.c.token_hash==digest(token),
                                                          db.sessions.c.expires_at>time.time())).mappings().first()
            if not session: raise HTTPException(401, 'Session expired')
            user = db.one(conn, db.profiles, session['user_id'])
        else:
            user_info = supabase_auth('user', token=token)
            user = ensure_profile(conn, user_info)
        if not user: raise HTTPException(403, 'Account unavailable')
        return public_profile(user, private=True)

def connection_auth(request: Request, _credential=Depends(HTTPBearer(auto_error=False,scheme_name='AgentConnectionToken'))):
    with db.tx() as conn:
        rows = db.rows(conn, db.connections, db.connections.c.token_hash==digest(bearer(request)), db.connections.c.revoked==False)
        if not rows: raise HTTPException(401, 'Invalid or revoked connection token')
        connection = rows[0]
        db.change(conn, db.connections, connection['id'], last_seen_at=db.now())
        return connection

def encrypt(value): return config.cipher().encrypt(value.encode()).decode()
def decrypt(value): return config.cipher().decrypt(value.encode()).decode()
