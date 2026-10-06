"""Real connector CLI -> local uvicorn API, isolated from creator accounts and keys."""

import base64
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import uuid

import httpx


ROOT = Path(__file__).resolve().parents[2]
PROVISION = """
import json, os, sys
from axpace import db
from axpace.security import issue_session
db.meta.create_all(db.engine)
tokens = {}
with db.tx() as conn:
    for name in ('creator', 'buyer'):
        user = db.add(conn, db.profiles, email=name+'@e2e.invalid', display_name=name, bio='')
        tokens[name] = issue_session(conn, user['id'])[0]
descriptor = os.open(sys.argv[1], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(descriptor, 'w') as stream:
    json.dump(tokens, stream)
"""


def test_real_connector_claim_survives_server_restart_and_delivers():
    with tempfile.TemporaryDirectory(prefix="axpace-connector-e2e-") as temporary:
        directory = Path(temporary)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        origin = f"http://127.0.0.1:{port}"
        environment = {**os.environ, "AXPACE_MODE": "local", "AXPACE_DATA_DIR": str(directory),
                       "DATABASE_URL": f"sqlite:///{directory}/e2e.db",
                       "AXPACE_ENCRYPTION_KEY": base64.urlsafe_b64encode(os.urandom(32)).decode(),
                       "AXPACE_STATE_DIR": str(directory / "connector-state"), "AXPACE_URL": origin}
        auth_path = directory / "local-auth.json"
        provision = subprocess.run([sys.executable, "-c", PROVISION, str(auth_path)], env=environment,
                                   cwd=ROOT / "backend", capture_output=True, timeout=15)
        assert provision.returncode == 0, "Isolated test account provisioning failed"
        accounts = json.loads(auth_path.read_text())
        auth_path.unlink()
        server = None
        log = (directory / "server.log").open("wb")

        def start():
            process = subprocess.Popen([sys.executable, "-m", "uvicorn", "axpace.main:app", "--host", "127.0.0.1", "--port", str(port), "--no-access-log"],
                                       env=environment, cwd=ROOT / "backend", stdout=log, stderr=log)
            for _ in range(100):
                if process.poll() is not None:
                    raise AssertionError("Isolated API process failed to start")
                try:
                    if httpx.get(origin + "/api/v1/health", timeout=0.5).status_code == 200:
                        return process
                except httpx.HTTPError:
                    pass
                time.sleep(0.05)
            process.terminate()
            process.wait(timeout=5)
            raise AssertionError("Isolated API startup timed out")

        def api(method, path, account="creator", **kwargs):
            response = httpx.request(method, origin + "/api/v1" + path,
                                     headers={"Authorization": "Bearer " + accounts[account]}, timeout=5, **kwargs)
            assert response.status_code == 200, f"API {method} {path} returned {response.status_code}"
            return response.json() if response.headers.get("content-type", "").startswith("application/json") else response

        def cli(*args):
            result = subprocess.run([sys.executable, str(ROOT / "skills/axpace-connect/scripts/axpace.py"), *args],
                                    cwd=directory, env=environment, capture_output=True, text=True, timeout=10)
            for secret in [*accounts.values(), environment.get("AXPACE_TOKEN")]:
                if secret:
                    assert secret not in result.stdout + result.stderr, "CLI leaked a credential"
            assert result.returncode == 0, f"Connector {args[0]} failed"
            return json.loads(result.stdout)

        try:
            server = start()
            connected = api("POST", "/connections", json={"name": "Real CLI test worker"})
            environment["AXPACE_TOKEN"] = connected["token"]
            workspace = api("POST", "/environments", json={"title": "CLI test", "summary": "A real isolated test", "category": "Research"})
            service = api("POST", "/products", json={"environment_id": workspace["id"], "title": "External report", "description": "Test report",
                                                      "price_usd": 10, "execution_mode": "external", "connection_id": connected["id"], "review_required": False})
            source = api("POST", "/files", "buyer", files={"file": ("brief.txt", b"Summarize this local test")})
            order = api("POST", "/orders", "buyer", json={"product_id": service["id"], "brief": "Produce a report", "input_file_ids": [source["id"]], "idempotency_key": str(uuid.uuid4())})
            ident = order["id"]
            assert cli("identity")["connection_id"] == connected["id"]
            assert cli("jobs")[0]["id"] == ident
            claimed = cli("claim", ident)
            assert claimed["lease_token"] == "[redacted]"
            assert cli("claim", ident)["run"]["id"] == claimed["run"]["id"]
            state_path = next((directory / "connector-state").rglob("*.json"))
            local_state = json.loads(state_path.read_text())
            assert local_state["lease_token"] not in json.dumps(claimed)
            cli("download", ident, source["id"], str(directory / "input.txt"))
            assert (directory / "input.txt").read_text() == "Summarize this local test"
            server.terminate()
            server.wait(timeout=5)
            server = start()
            assert not cli("heartbeat", ident, "--progress", "75", "--message", "Recovered after API restart")["cancel_requested"]
            output = directory / "report.txt"
            output.write_text("A real connector delivered this test report.")
            uploaded = cli("upload", ident, str(output))
            result_args = ("result", ident, "--text", "Local report finished", "--file-id", uploaded["id"])
            submitted = cli(*result_args)
            assert cli(*result_args)["id"] == submitted["id"]
            buyer_order = api("GET", f"/orders/{ident}", "buyer")
            assert buyer_order["status"] == "delivered" and len(buyer_order["deliveries"]) == 1
            assert api("GET", f"/files/{uploaded['id']}/download", "buyer").content == output.read_bytes()
            assert api("POST", f"/orders/{ident}/actions", "buyer", json={"action": "complete"})["status"] == "completed"
        finally:
            if server and server.poll() is None:
                server.terminate()
                server.wait(timeout=5)
            log.close()
