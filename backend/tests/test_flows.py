"""Isolated API acceptance checks: python -m pytest tests/test_flows.py."""

import atexit
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
import os
from pathlib import Path
import tempfile
from types import SimpleNamespace
from unittest.mock import patch
from zoneinfo import ZoneInfo

from cryptography.fernet import Fernet

_temporary = tempfile.TemporaryDirectory(prefix="axpace-flows-")
atexit.register(_temporary.cleanup)
os.environ.update(AXPACE_MODE="local", AXPACE_DATA_DIR=_temporary.name,
                  DATABASE_URL=f"sqlite:///{_temporary.name}/test.db",
                  AXPACE_ENCRYPTION_KEY=Fernet.generate_key().decode())

from fastapi.testclient import TestClient
import pytest

from axpace import db, main
from axpace.security import decrypt, issue_session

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


def product(api, creator="creator", mode="manual", connection_id=None, review=True, revisions=1):
    environment = call(api, creator, "POST", "/environments", json={
        "title": "Research workflow", "summary": "A useful environment", "category": "Research",
        "tools": ["Web"], "roles": ["Private role"], "steps": ["Private procedure"],
        "use_cases": ["Private example"], "public_fields": ["tools"],
    })
    body = {"environment_id": environment["id"], "title": "A research report", "description": "Five pages",
            "price_usd": 15, "execution_mode": mode, "review_required": review, "revision_limit": revisions,
            "connection_id": connection_id}
    return call(api, creator, "POST", "/products", json=body), body, environment


def order(api, item, buyer="buyer", file_ids=None, key=None):
    payload = {"product_id": item["id"], "brief": "Research the supplied material",
               "input_file_ids": file_ids or [], "idempotency_key": key or db.uid()}
    return call(api, buyer, "POST", "/orders", json=payload), payload


def action(api, actor, ident, name, expected=200, **fields):
    return call(api, actor, "POST", f"/orders/{ident}/actions", expected, json={"action": name, **fields})


def connection(api, creator="creator"):
    record = call(api, creator, "POST", "/connections", json={"name": "Agent host"})
    return record, {"Authorization": "Bearer " + record["token"]}


def claim(api, token, ident, key=None, expected=200):
    return call(api, token, "POST", f"/connector/jobs/{ident}/claim", expected,
                json={"claim_id": key or db.uid()})


def test_manual_snapshot_review_revision_and_private_files(api):
    item, original, environment = product(api)
    visible = call(api, "buyer", "GET", f"/environments/{environment['id']}")
    assert visible["tools"] == ["Web"]
    assert all(field not in visible for field in ("roles", "steps", "use_cases"))
    assert call(api, "creator", "GET", f"/environments/{environment['id']}")["roles"] == ["Private role"]
    call(api, "other_creator", "PUT", f"/products/{item['id']}", 404, json=original)
    source = call(api, "buyer", "POST", "/files", files={"file": ("../../input.html", b"<script>input</script>", "text/html")})
    assert source["name"] == "input.html" and "object_key" not in source
    request, payload = order(api, item, file_ids=[source["id"]])
    ident = request["id"]
    assert "execution_cipher" not in request and "idempotency_key" not in request
    assert call(api, "buyer", "POST", "/orders", json=payload)["id"] == ident
    call(api, "buyer", "POST", "/orders", 409, json={**payload, "brief": "Changed"})
    call(api, "buyer", "POST", "/orders", 400, json={**payload, "idempotency_key": db.uid()})
    call(api, "creator", "PUT", f"/products/{item['id']}", json={**original, "price_usd": 999, "revision_limit": 0, "review_required": False})
    snapshot = call(api, "buyer", "GET", f"/orders/{ident}")["product_snapshot"]
    assert snapshot["price_usd"] == 15 and snapshot["revision_limit"] == 1 and snapshot["review_required"]
    call(api, "other_creator", "GET", f"/orders/{ident}", 404)
    call(api, "other_buyer", "GET", f"/files/{source['id']}/download", 404)
    assert api.client.get(P + f"/files/{source['id']}/download").status_code == 401
    for name in ("start", "submit", "approve", "retry"):
        action(api, "buyer", ident, name, 403)
    for name in ("revise", "complete"):
        action(api, "creator", ident, name, 403)
    action(api, "creator", ident, "start")
    result_file = call(api, "creator", "POST", "/files", data={"order_id": ident},
                       files={"file": ("output.html", b"<script>output</script>", "text/html")})
    submission = db.uid()
    reviewed = action(api, "creator", ident, "submit", text="Private draft", file_ids=[result_file["id"]], submission_id=submission)
    assert reviewed["status"] == "review"
    replay = action(api, "creator", ident, "submit", text="Private draft", file_ids=[result_file["id"]], submission_id=submission)
    assert len(replay["deliveries"]) == 1
    action(api, "creator", ident, "submit", 409, text="Changed draft", file_ids=[result_file["id"]], submission_id=submission)
    buyer_view = call(api, "buyer", "GET", f"/orders/{ident}")
    assert buyer_view["deliveries"] == []
    assert result_file["id"] not in [f["id"] for f in buyer_view["files"]]
    call(api, "buyer", "GET", f"/files/{result_file['id']}/download", 404)
    call(api, "other_creator", "GET", f"/files/{result_file['id']}/download", 404)
    action(api, "buyer", ident, "complete", 409)
    action(api, "creator", ident, "approve")
    download = call(api, "buyer", "GET", f"/files/{result_file['id']}/download")
    assert download.headers["content-type"] == "application/octet-stream"
    assert download.headers["content-disposition"].startswith("attachment;")
    assert "sandbox" in download.headers["content-security-policy"]
    assert download.headers["x-content-type-options"] == "nosniff"
    action(api, "buyer", ident, "revise", text="Please improve the conclusion")
    action(api, "creator", ident, "start")
    action(api, "creator", ident, "submit", text="Revised report", submission_id=db.uid())
    assert len(call(api, "buyer", "GET", f"/orders/{ident}")["deliveries"]) == 1
    action(api, "creator", ident, "approve")
    action(api, "buyer", ident, "revise", 409, text="Another revision")
    assert action(api, "buyer", ident, "complete")["status"] == "completed"


def test_unassigned_creator_upload_is_bound_when_delivered(api):
    item, _, _ = product(api, review=False)
    job, _ = order(api, item)
    action(api, "creator", job["id"], "start")
    file = call(api, "creator", "POST", "/files", files={"file": ("result.txt", b"Finished")})
    action(api, "creator", job["id"], "submit", file_ids=[file["id"]], submission_id=db.uid())
    buyer_view = call(api, "buyer", "GET", f"/orders/{job['id']}")
    assert file["id"] in [f["id"] for f in buyer_view["files"]]
    assert call(api, "buyer", "GET", f"/files/{file['id']}/download").content == b"Finished"


def test_manual_cancellation_waits_for_creator_confirmation(api):
    item, _, _ = product(api, review=False)
    job, _ = order(api, item)
    action(api, "creator", job["id"], "start")
    cancelled = action(api, "buyer", job["id"], "cancel")
    assert cancelled["status"] == "cancel_requested"
    assert action(api, "buyer", job["id"], "cancel")["status"] == "cancel_requested"
    action(api, "buyer", job["id"], "cancelled", 403)
    action(api, "creator", job["id"], "submit", 409, text="Late output", submission_id=db.uid())
    assert action(api, "creator", job["id"], "cancelled")["status"] == "cancelled"


def test_connector_leases_replays_cancellation_revocation_and_isolation(api):
    linked, token = connection(api)
    _, foreign_token = connection(api, "other_creator")
    assert call(api, token, "GET", "/connector/identity")["connection_id"] == linked["id"]
    item, _, _ = product(api, mode="external", connection_id=linked["id"])
    source = call(api, "buyer", "POST", "/files", files={"file": ("brief.txt", b"Brief")})
    job, _ = order(api, item, file_ids=[source["id"]])
    ident = job["id"]
    assert call(api, token, "GET", "/connector/jobs")[0]["id"] == ident
    assert call(api, foreign_token, "GET", "/connector/jobs") == []
    claim(api, foreign_token, ident, expected=404)
    claim_id = db.uid()
    claimed = claim(api, token, ident, claim_id)
    replay = claim(api, token, ident, claim_id)
    assert replay["run"]["id"] == claimed["run"]["id"]
    assert replay["lease_token"] == claimed["lease_token"]
    claim(api, token, ident, expected=409)
    run_id = claimed["run"]["id"]
    lease = {**token, "X-Axpace-Lease": claimed["lease_token"]}
    call(api, "creator", "PUT", "/credentials/openai", json={"api_key": "sk-test-only-not-a-real-key-1234567890"})
    with patch("axpace.openai_provider.OpenAIProvider") as provider:
        action(api, "creator", ident, "reconcile", 409)
        provider.assert_not_called()
    report = {"run_id": run_id, "progress": 25, "message": "Progress"}
    call(api, token, "POST", f"/connector/jobs/{ident}/heartbeat", 403, json=report)
    call(api, {**token, "X-Axpace-Lease": "wrong"}, "POST", f"/connector/jobs/{ident}/heartbeat", 403, json=report)
    call(api, lease, "POST", f"/connector/jobs/{ident}/heartbeat", 409, json={**report, "run_id": db.uid()})
    assert not call(api, lease, "POST", f"/connector/jobs/{ident}/heartbeat", json=report)["cancel_requested"]
    assert call(api, lease, "GET", f"/connector/jobs/{ident}/files/{source['id']}").content == b"Brief"
    call(api, foreign_token, "GET", f"/connector/jobs/{ident}/files/{source['id']}", 404)
    output = call(api, lease, "POST", "/connector/files", data={"order_id": ident, "run_id": run_id}, files={"file": ("result.txt", b"Output")})
    delivery = {"run_id": run_id, "submission_id": db.uid(), "text": "Report", "file_ids": [output["id"]]}
    unrelated = call(api, "other_creator", "POST", "/files", files={"file": ("private.txt", b"Another creator's file")})
    for forbidden_file in (source, unrelated):
        call(api, lease, "POST", f"/connector/jobs/{ident}/result", 400,
             json={**delivery, "file_ids": [forbidden_file["id"]]})
    result = call(api, lease, "POST", f"/connector/jobs/{ident}/result", json=delivery)
    assert call(api, lease, "POST", f"/connector/jobs/{ident}/result", json=delivery)["id"] == result["id"]
    call(api, lease, "POST", f"/connector/jobs/{ident}/result", 409, json={**delivery, "text": "Changed"})
    call(api, lease, "POST", f"/connector/jobs/{ident}/result", 409, json={**delivery, "submission_id": db.uid()})
    assert call(api, "buyer", "GET", f"/orders/{ident}")["deliveries"] == []
    action(api, "creator", ident, "approve")
    action(api, "buyer", ident, "revise", text="Expand the conclusion")
    revised = claim(api, token, ident)
    fresh_lease = {**token, "X-Axpace-Lease": revised["lease_token"]}
    call(api, lease, "POST", f"/connector/jobs/{ident}/heartbeat", 409, json=report)
    assert action(api, "buyer", ident, "cancel")["status"] == "cancel_requested"
    fresh_report = {"run_id": revised["run"]["id"]}
    assert call(api, fresh_lease, "POST", f"/connector/jobs/{ident}/heartbeat", json=fresh_report)["cancel_requested"]
    assert call(api, fresh_lease, "POST", f"/connector/jobs/{ident}/cancelled", json=fresh_report)["status"] == "cancelled"
    call(api, fresh_lease, "POST", f"/connector/jobs/{ident}/cancelled", json=fresh_report)
    other_job, _ = order(api, item)
    active = claim(api, token, other_job["id"])
    call(api, "other_creator", "DELETE", f"/connections/{linked['id']}", 404)
    call(api, "creator", "DELETE", f"/connections/{linked['id']}")
    call(api, token, "GET", "/connector/identity", 401)
    assert call(api, "creator", "GET", f"/orders/{other_job['id']}")["status"] == "unknown"
    action(api, "creator", other_job["id"], "retry", 409)
    with db.tx() as conn:
        assert db.one(conn, db.runs, active["run"]["id"])["status"] == "unknown"
        saved = db.one(conn, db.connections, linked["id"])
        assert saved["token_hash"] != linked["token"]


def test_agent_settings_keys_and_pending_actions_stay_private(api):
    fake_key = "sk-test-only-not-a-real-key-1234567890"
    private_instructions = "Private creator workflow prompt 47129"
    call(api, "creator", "PUT", "/credentials/openai", json={"api_key": fake_key})
    assert call(api, "creator", "GET", "/credentials/openai")["configured"]
    assert not call(api, "other_creator", "GET", "/credentials/openai")["configured"]
    agent_body = {"name": "Researcher", "model": "gpt-6-astra", "instructions": private_instructions,
                  "config": {"environment": {"type": "none"}}}
    agent = call(api, "creator", "POST", "/agents", json=agent_body)
    assert call(api, "other_creator", "GET", "/agents") == []
    call(api, "other_creator", "PUT", f"/agents/{agent['id']}", 404, json=agent_body)
    item, body, _ = product(api)
    item = call(api, "creator", "PUT", f"/products/{item['id']}", json={**body, "execution_mode": "openai", "agent_id": agent["id"]})
    job, _ = order(api, item)
    with db.tx() as conn:
        credential = db.rows(conn, db.credentials)[0]
        saved_agent = db.one(conn, db.agents, agent["id"])
        saved_order = db.one(conn, db.orders, job["id"])
        assert fake_key not in credential["cipher"] and decrypt(credential["cipher"]) == fake_key
        assert private_instructions not in saved_agent["config_cipher"]
        assert private_instructions in decrypt(saved_order["execution_cipher"])
        db.add(conn, db.runs, creator_id=api.users["creator"]["id"], order_id=job["id"], status="needs_input", started_at=db.now(),
               data={"actions": [{"arguments": "Private tool context 9353"}], "turn_id": "private-turn", "usage": {"total_tokens": 5}})
    for path in ("/catalog", f"/profiles/{api.users['creator']['id']}", f"/orders/{job['id']}"):
        response = call(api, "buyer", "GET", path)
        assert fake_key not in str(response) and private_instructions not in str(response)
        assert "Private tool context 9353" not in str(response)
    assert call(api, "creator", "GET", f"/orders/{job['id']}")["runs"][0]["actions"]
    response = api.client.post(P + "/connections", headers={**api.headers["creator"], "Origin": "https://untrusted.example"}, json={"name": "Unexpected"})
    assert response.status_code == 403


def test_stale_external_run_recovers_only_with_existing_valid_lease(api):
    linked, token = connection(api)
    item, _, _ = product(api, mode="external", connection_id=linked["id"], review=False)
    job, _ = order(api, item)
    ident = job["id"]
    claimed = claim(api, token, ident)
    run_id = claimed["run"]["id"]
    lease = {**token, "X-Axpace-Lease": claimed["lease_token"]}
    with db.tx() as conn:
        db.change(conn, db.orders, ident, status="unknown")
        db.change(conn, db.runs, run_id, status="unknown", data={"error": "Connection stale; verify existing execution"})
    report = {"run_id": run_id, "progress": 60, "message": "Resuming the existing execution"}
    call(api, {**token, "X-Axpace-Lease": "foreign-lease"}, "POST", f"/connector/jobs/{ident}/heartbeat", 403, json=report)
    assert call(api, "creator", "GET", f"/orders/{ident}")["status"] == "unknown"
    claim(api, token, ident, expected=409)
    recovered = call(api, lease, "POST", f"/connector/jobs/{ident}/heartbeat", json=report)
    assert recovered["status"] == "running" and not recovered["cancel_requested"]
    with db.tx() as conn:
        assert db.one(conn, db.runs, run_id)["status"] == "running"
        assert len(db.rows(conn, db.runs, db.runs.c.order_id == ident)) == 1
    result = call(api, lease, "POST", f"/connector/jobs/{ident}/result", json={
        "run_id": run_id, "submission_id": db.uid(), "text": "Completed the original execution", "file_ids": [],
    })
    assert result["published"]
    assert call(api, "buyer", "GET", f"/orders/{ident}")["status"] == "delivered"


def test_claim_concurrency_and_korean_daily_limit_are_creator_scoped(api):
    linked, token = connection(api)
    item, _, _ = product(api, mode="external", connection_id=linked["id"], review=False)
    jobs = [order(api, item)[0] for _ in range(3)]

    def concurrent_claim(job):
        return api.client.post(CP + f"/jobs/{job['id']}/claim", headers=token, json={"claim_id": db.uid()})

    with ThreadPoolExecutor(max_workers=3) as workers:
        responses = list(workers.map(concurrent_claim, jobs))
    assert sorted(r.status_code for r in responses) == [200, 200, 409]
    denied_job = jobs[next(i for i, r in enumerate(responses) if r.status_code == 409)]
    midnight = datetime.now(ZoneInfo("Asia/Seoul")).replace(hour=0, minute=0, second=0, microsecond=0).astimezone(timezone.utc)
    with db.tx() as conn:
        existing = db.rows(conn, db.runs)
        for run in existing:
            db.change(conn, db.runs, run["id"], status="completed", finished_at=db.now())
        for _ in range(27):
            db.add(conn, db.runs, creator_id=api.users["creator"]["id"], order_id=jobs[0]["id"], status="completed", data={}, started_at=db.now())
        db.add(conn, db.runs, creator_id=api.users["creator"]["id"], order_id=jobs[0]["id"], status="completed", data={},
               started_at=(midnight - timedelta(seconds=1)).isoformat())
    claim(api, token, denied_job["id"])  # Start 30 today; the previous Seoul day is excluded.
    fourth, _ = order(api, item)
    claim(api, token, fourth["id"], expected=429)
    other_link, other_token = connection(api, "other_creator")
    other_item, _, _ = product(api, creator="other_creator", mode="external", connection_id=other_link["id"])
    other_job, _ = order(api, other_item)
    claim(api, other_token, other_job["id"])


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
    denied = api.client.put(P + '/credentials/openai', headers=api.headers['creator'], json={'api_key': 'secret-short'})
    assert denied.status_code == 422 and 'secret-short' not in denied.text
    cross_site = api.client.post(P + '/auth/refresh', headers={'Origin': 'https://evil.example'})
    assert cross_site.status_code == 403
    assert api.client.post(P + '/auth/logout', headers={'Authorization': 'Bearer ' + new}).status_code == 200
    assert api.client.get(P + '/me', headers={'Authorization': 'Bearer ' + new}).status_code == 401


def test_configuration_import_and_private_storage(api):
    import json
    from axpace.imports import LIMIT
    openai = {'agent': {'name':'Research','model':'gpt-test','instructions':'private instructions',
                       'tools':[{'type':'mcp','server_label':'Research MCP','headers':{'Authorization':'private-value'}}],
                       'max_tokens':1234,'reasoning':{'effort':'high'},'text':{'format':{'type':'json_object'}}},
              'environment':{'type':'none','skills':[{'name':'Research notes'}]}}
    preview = call(api,'creator','POST','/configuration-imports/preview',json={
        'documents':[{'name':'agent.json','text':json.dumps(openai)}]})
    assert preview['inventory']['model']=='gpt-test'
    assert preview['inventory']['mcp']==['Research MCP']
    assert preview['inventory']['skills']==['Research notes']
    assert preview['configuration']['documents'][0]['config']['agent']['max_tokens']==1234
    assert 'private-value' not in json.dumps(preview)
    payload={'title':'Imported','summary':'My setup','category':'Research','public_fields':[],
             'tools':preview['tools'],'configuration':preview['configuration']}
    saved=call(api,'creator','POST','/environments',json=payload)
    assert saved['configuration']==preview['configuration']
    with db.tx() as conn:
        assert 'private instructions' not in json.dumps(db.one(conn,db.environments,saved['id']))
    for path in [f"/environments/{saved['id']}",'/catalog',f"/profiles/{api.users['creator']['id']}"]:
        public=call(api,'buyer','GET',path)
        assert 'configuration' not in json.dumps(public)
        assert 'private instructions' not in json.dumps(public)
        assert 'Research MCP' not in json.dumps(public)
    payload.pop('configuration')
    assert call(api,'creator','PUT',f"/environments/{saved['id']}",json=payload)['configuration']
    payload['configuration']=None
    assert 'configuration' not in call(api,'creator','PUT',f"/environments/{saved['id']}",json=payload)
    markdown='---\nname: Writer\nmodel:\n  id: claude-test\nskills:\n  - name: Editor\n---\nPrivate writing instructions'
    claude=call(api,'creator','POST','/configuration-imports/preview',json={'documents':[{'name':'writer.md','text':markdown}]})
    assert claude['inventory']['provider']=='claude' and claude['inventory']['skills']==['Editor']
    skill=call(api,'creator','POST','/configuration-imports/preview',json={'documents':[
        {'name':'writer/SKILL.md','text':'---\nname: writer\ndescription: Writes notes\n---\nWrite notes.'}]})
    assert skill['title']=='writer' and skill['inventory']['has_instructions']
    for name,text in [('bad.json','[]'),('bad.json','{"foo":1}'),('agent.md','---\nname: &a x\nmodel: *a\n---\nTest'),('../agent.json','{}')]:
        call(api,'creator','POST','/configuration-imports/preview',422,json={'documents':[{'name':name,'text':text}]})
    call(api,'creator','POST','/configuration-imports/preview',413,json={'documents':[{'name':'agent.json','text':'가'*(LIMIT//2)}]})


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


def test_workers_do_not_accept_unserviceable_hosted_jobs(api, monkeypatch):
    from axpace import config
    item, body, _ = product(api)
    with db.tx() as conn:
        row = db.one(conn, db.products, item['id'])
        db.change(conn, db.products, item['id'], data={**row['data'], 'execution_mode':'openai'})
    monkeypatch.setattr(config, 'MANAGED_EXECUTION', False)
    assert api.client.get(P+'/health').json()['managed_execution'] is False
    call(api, 'creator', 'POST', '/products', expected=409, json={**body,'execution_mode':'openai'})
    call(api, 'buyer', 'POST', '/orders', expected=409, json={
        'product_id':item['id'], 'brief':'This must not get stranded', 'idempotency_key':'unavailable-executor', 'input_file_ids':[]})
    with db.tx() as conn: assert not db.rows(conn, db.orders)


def test_packaged_connector_download_still_requires_auth(api, monkeypatch):
    from axpace import config
    monkeypatch.setattr(config, 'SKILL_ARCHIVE', b'packaged-skill')
    assert api.client.get(P+'/skills/axpace-connect.zip').status_code == 401
    response = call(api, 'creator', 'GET', '/skills/axpace-connect.zip')
    assert response.content == b'packaged-skill'


def test_external_heartbeat_expiry_without_hosted_executor(api):
    from axpace import service
    conn, headers = connection(api)
    item, _, _ = product(api, mode='external', connection_id=conn['id'])
    job, _ = order(api, item)
    claimed = claim(api, headers, job['id'])
    ident = claimed['run']['id']
    with db.tx() as c:
        db.change(c, db.runs, ident, last_seen_at=(datetime.now(timezone.utc)-timedelta(minutes=3)).isoformat())
    service.expire_external_runs()
    with db.tx() as c:
        assert db.one(c, db.orders, job['id'])['status'] == 'unknown'
        db.change(c, db.runs, ident, started_at=(datetime.now(timezone.utc)-timedelta(hours=2)).isoformat())
    service.expire_external_runs()
    with db.tx() as c:
        assert db.one(c, db.orders, job['id'])['status'] == 'cancel_requested'
    service.expire_external_runs()
    with db.tx() as c: assert db.one(c, db.runs, ident)['status'] == 'cancel_requested'
