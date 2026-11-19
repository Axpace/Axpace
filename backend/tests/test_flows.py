"""Isolated API acceptance checks for accounts, connection tokens and skill downloads."""

import atexit
import os
from pathlib import Path
import tempfile
from types import SimpleNamespace

from cryptography.fernet import Fernet

_temporary = tempfile.TemporaryDirectory(prefix="axpace-flows-")
atexit.register(_temporary.cleanup)
os.environ.update(AXPACE_MODE="local", AXPACE_DATA_DIR=_temporary.name,
                  DATABASE_URL=f"sqlite:///{_temporary.name}/test.db",
                  AXPACE_ENCRYPTION_KEY=Fernet.generate_key().decode())

from fastapi.testclient import TestClient
import pytest

from axpace import db, main
from axpace.security import issue_session

P = "/api/v1"
CP = P + "/connector"


class IsolatedAPI(SimpleNamespace):
    def __repr__(self):
        return "IsolatedAPI(credentials hidden)"


@pytest.fixture
def api():
    assert str(Path(_temporary.name)) in str(db.engine.url), "Never run flow tests on a real database"
    db.meta.drop_all(db.engine)
    with TestClient(main.app) as client:
        users, headers = {}, {}
        with db.tx() as conn:
            for role in ("creator", "other_creator", "buyer", "other_buyer"):
                users[role] = db.add(conn, db.profiles, email=f"{role}@example.test", display_name=role, bio="")
                token, _ = issue_session(conn, users[role]["id"])
                headers[role] = {"Authorization": f"Bearer {token}"}
        yield IsolatedAPI(client=client, users=users, headers=headers)


def call(api, actor, method, path, expected=200, **kwargs):
    headers = api.headers[actor] if isinstance(actor, str) else actor
    response = api.client.request(method, P + path, headers=headers, **kwargs)
    assert response.status_code == expected, response.text
    return response.json() if response.headers.get("content-type", "").startswith("application/json") else response


def connection(api, creator="creator"):
    record = call(api, creator, "POST", "/connections", json={"name": "Agent host"})
    return record, {"Authorization": "Bearer " + record["token"]}



def test_login_refresh_logout_and_secret_validation_errors(api):
    from axpace.security import password_hash
    user = api.users['buyer']
    with db.tx() as conn:
        db.change(conn, db.profiles, user['id'], password_hash=password_hash('local-test-passphrase'))
    login = api.client.post(P + '/auth/login', json={'email': user['email'], 'password': 'local-test-passphrase'})
    assert login.status_code == 200
    old = login.json()['access_token']
    assert 'refresh_token' not in login.json()
    assert 'HttpOnly' in login.headers['set-cookie'] and 'SameSite=strict' in login.headers['set-cookie']
    refreshed = api.client.post(P + '/auth/refresh')
    assert refreshed.status_code == 200
    new = refreshed.json()['access_token']
    assert api.client.get(P + '/me', headers={'Authorization': 'Bearer ' + old}).status_code == 401
    denied = api.client.post(P + '/auth/login', json={'email': user['email'], 'password': ''})
    assert denied.status_code == 422 and 'local-test-passphrase' not in denied.text
    cross_site = api.client.post(P + '/auth/refresh', headers={'Origin': 'https://evil.example'})
    assert cross_site.status_code == 403
    assert api.client.post(P + '/auth/logout', headers={'Authorization': 'Bearer ' + new}).status_code == 200
    assert api.client.get(P + '/me', headers={'Authorization': 'Bearer ' + new}).status_code == 401


def test_cloud_password_recovery_guards_and_update(api, monkeypatch):
    from axpace import config, security
    from fastapi import HTTPException
    monkeypatch.setattr(config, 'MODE', 'supabase')
    main.attempts.clear()
    calls = []
    user = api.users['buyer']
    def auth(path, data=None, token=None, method=None):
        calls.append((path, data, token, method))
        if path == 'verify':
            if data['token_hash'] == 'expired': raise HTTPException(401, 'Expired link')
            return {'access_token': 'verified-access', 'user': {'id': user['id'], 'email':user['email'], 'email_confirmed_at':'confirmed'}}
        if path == 'user' and method is None:
            if token != 'verified-access': raise HTTPException(401, 'Invalid access')
            return {'id': user['id'], 'email':user['email'], 'email_confirmed_at':'confirmed'}
        return {}
    monkeypatch.setattr(main, 'supabase_auth', auth)
    monkeypatch.setattr(security, 'supabase_auth', auth)
    origin = config.ORIGINS[0]
    assert api.client.post(P+'/auth/recover',json={'email':'buyer@example.test'}).status_code == 403
    r=api.client.post(P+'/auth/recover',headers={'Origin':origin},json={'email':'buyer@example.test'})
    assert r.status_code == 200
    assert 'redirect_to=' in calls[-1][0] and '%2Fauth%2Fpassword' in calls[-1][0]
    assert api.client.post(P+'/auth/verify-link',json={'token_hash':'expired','type':'recovery'}).status_code == 401
    assert api.client.post(P+'/auth/verify-link',json={'token_hash':'valid','type':'signup'}).status_code == 200
    r=api.client.post(P+'/auth/verify-link',json={'token_hash':'valid','type':'recovery'})
    assert r.json() == {'access_token':'verified-access'}
    assert api.client.put(P+'/auth/password',json={'password':'a-new-long-password'}).status_code == 401
    headers={'Authorization':'Bearer verified-access'}
    r=api.client.put(P+'/auth/password',headers=headers,json={'password':'tiny-secret'})
    assert r.status_code == 422 and 'tiny-secret' not in r.text
    r=api.client.put(P+'/auth/password',headers=headers,json={'password':'a-new-long-password'})
    assert r.status_code == 200
    assert calls[-1] == ('user',{'password':'a-new-long-password'},'verified-access','PUT')
    for _ in range(2):
        assert api.client.post(P+'/auth/recover',headers={'Origin':origin},json={'email':'buyer@example.test'}).status_code == 200
    assert api.client.post(P+'/auth/recover',headers={'Origin':origin},json={'email':'buyer@example.test'}).status_code == 429


def test_public_registration_and_verified_profile(api, monkeypatch):
    from axpace import config, security
    from uuid import uuid4
    monkeypatch.setattr(config, 'MODE', 'supabase')
    main.attempts.clear()
    info = {'id':str(uuid4()), 'email':'new@example.test', 'email_confirmed_at':'now',
            'user_metadata':{'display_name':'New member','role':'admin'}}
    calls = []
    def auth(path, data=None, token=None, method=None, **kwargs):
        calls.append((path, data))
        if path == 'user': return dict(info)
        return {'access_token':'access','refresh_token':'refresh','user':dict(info)}
    monkeypatch.setattr(main, 'supabase_auth', auth)
    monkeypatch.setattr(security, 'supabase_auth', auth)
    payload = {'email':info['email'], 'password':'a-long-test-password', 'display_name':'New member'}
    origin = {'Origin':config.ORIGINS[0]}
    assert api.client.post(P+'/auth/signup',json=payload).status_code == 403
    assert api.client.post(P+'/auth/signup',headers=origin,json={**payload,'password':'short'}).status_code == 422
    assert api.client.post(P+'/auth/signup',headers=origin,json=payload).json() == {'ok':True}
    assert '%2Fauth%2Fconfirm' in calls[-1][0]
    with db.tx() as conn: assert db.one(conn,db.profiles,info['id']) is None
    for _ in range(2):
        assert api.client.post(P+'/auth/resend',headers=origin,json={'email':info['email']}).status_code == 200
    assert api.client.post(P+'/auth/resend',headers=origin,json={'email':info['email']}).status_code == 429
    info['email_confirmed_at'] = None
    headers = {'Authorization':'Bearer access'}
    assert api.client.get(P+'/me',headers=headers).status_code == 403
    info['email_confirmed_at'] = 'now'
    for _ in range(2):
        response = api.client.get(P+'/me',headers=headers)
        assert response.status_code == 200 and response.json()['id'] == info['id']
        assert 'role' not in response.json()
    with db.tx() as conn: assert len(db.rows(conn,db.profiles,db.profiles.c.id==info['id'])) == 1
    assert api.client.post(P+'/auth/login',json={'email':info['email'],'password':payload['password']}).status_code == 200
    assert api.client.post(P+'/auth/refresh',headers={'Cookie':'axpace_refresh=refresh'}).status_code == 200
    assert api.client.post(P+'/auth/logout',headers=headers).status_code == 200
    assert calls[-1][0] == 'logout?scope=local'
    info['id'] = str(uuid4())
    assert api.client.get(P+'/me',headers=headers).status_code == 409


def test_connections_skill_download_and_retired_routes(api, monkeypatch):
    from axpace import config
    record, token = connection(api)
    assert 'token' not in call(api, 'creator', 'GET', '/connections')[0]
    blocked = api.client.post(P + '/connections', headers={**api.headers['creator'], 'Origin': 'https://untrusted.example'}, json={'name': 'Unexpected'})
    assert blocked.status_code == 403
    call(api, 'buyer', 'DELETE', f"/connections/{record['id']}", 404)
    call(api, 'creator', 'DELETE', f"/connections/{record['id']}")
    call(api, token, 'GET', '/connector/harnesses', 401)

    monkeypatch.setattr(config, 'SKILL_ARCHIVES', {'axpace-harness': b'packaged-harness'})
    assert api.client.get(P + '/skills/axpace-harness.zip').status_code == 401
    assert call(api, 'creator', 'GET', '/skills/axpace-harness.zip').content == b'packaged-harness'
    call(api, 'creator', 'GET', '/skills/axpace-connect.zip', 404)

    for method, path in [('GET', '/products'), ('GET', '/orders'), ('POST', '/files'), ('GET', '/agents'), ('GET', '/credentials/openai'),
                         ('GET', '/connector/jobs'), ('POST', '/configuration-imports/preview'), ('POST', '/environments')]:
        assert api.client.request(method, P + path, headers=api.headers['creator']).status_code in (404, 405), path
    assert 'managed_execution' not in api.client.get(P + '/health').json()
