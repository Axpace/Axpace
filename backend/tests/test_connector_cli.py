"""Run: python -m unittest discover -s backend/tests -p test_connector_cli.py"""

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
from threading import Thread
import unittest


CLI = Path(__file__).resolve().parents[2] / "skills/axpace-connect/scripts/axpace.py"
ORDER = "11111111-1111-4111-8111-111111111111"
RUN = "22222222-2222-4222-8222-222222222222"
FILE = "33333333-3333-4333-8333-333333333333"
TOKEN, LEASE = "private-test-connection-token", "private-test-lease-token"


class ConnectorProtocolTest(unittest.TestCase):
    def test_private_state_idempotent_recovery_and_file_transfer(self):
        calls, claims, submissions = [], [], []

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def respond(self, payload):
                body = json.dumps(payload).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                calls.append(("GET", self.path, dict(self.headers), None))
                if self.path.endswith("/identity"):
                    self.respond({"connection_id": "connection-one", "creator_id": "creator-one", "name": "Test", "max_file_bytes": 128})
                elif self.path.endswith("/jobs"):
                    self.respond({"jobs": [{"id": ORDER}]})
                elif self.path.endswith("/files/" + FILE):
                    body = b"untrusted file content\x00"
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                else:
                    self.send_error(404)

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                payload = body if self.path.endswith("/files") else json.loads(body)
                calls.append(("POST", self.path, dict(self.headers), payload))
                if self.path.endswith("/claim"):
                    claims.append(payload["claim_id"])
                    if len(claims) == 1:
                        self.connection.shutdown(socket.SHUT_RDWR)
                        self.connection.close()
                        return
                    self.respond({"order": {"id": ORDER}, "run": {"id": RUN}, "lease_token": LEASE})
                elif self.path.endswith("/result"):
                    submissions.append(payload["submission_id"])
                    if len(submissions) == 1:
                        self.connection.shutdown(socket.SHUT_RDWR)
                        self.connection.close()
                        return
                    self.respond({"status": "review", "submission_id": payload["submission_id"]})
                elif self.path.endswith("/heartbeat"):
                    self.respond({"cancel_requested": True})
                elif self.path.endswith("/files"):
                    self.respond({"id": FILE, "name": "output.txt"})
                else:
                    self.respond({"ok": True})

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        worker = Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            with tempfile.TemporaryDirectory() as temporary:
                work = Path(temporary)
                environment = {**os.environ, "AXPACE_URL": f"http://127.0.0.1:{server.server_port}", "AXPACE_TOKEN": TOKEN, "AXPACE_STATE_DIR": str(work / "state")}

                def cli(*args, expected=0):
                    result = subprocess.run([sys.executable, str(CLI), *args], env=environment, text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, expected, result.stderr)
                    self.assertNotIn(TOKEN, result.stdout + result.stderr)
                    self.assertNotIn(LEASE, result.stdout + result.stderr)
                    return json.loads(result.stdout) if result.stdout else json.loads(result.stderr)

                self.assertEqual(cli("identity")["connection_id"], "connection-one")
                self.assertEqual(cli("jobs")["jobs"][0]["id"], ORDER)
                cli("claim", ORDER, expected=1)
                self.assertEqual(len(claims), 1, "A POST transport failure must not retry automatically")
                self.assertEqual(cli("claim", ORDER)["lease_token"], "[redacted]")
                self.assertEqual(claims[0], claims[1])
                saved = next((work / "state").rglob("*.json"))
                self.assertEqual(json.loads(saved.read_text())["lease_token"], LEASE)
                if os.name != "nt":
                    self.assertEqual(saved.stat().st_mode & 0o777, 0o600)
                    self.assertEqual(saved.parent.stat().st_mode & 0o777, 0o700)
                self.assertTrue(cli("heartbeat", ORDER, "--progress", "50", "--message", "Halfway")["cancel_requested"])
                destination = work / "input.bin"
                cli("download", ORDER, FILE, str(destination))
                self.assertEqual(destination.read_bytes(), b"untrusted file content\x00")
                cli("download", ORDER, FILE, str(destination), expected=1)
                output = work / "output.txt"
                output.write_text("order output", encoding="utf-8")
                self.assertEqual(cli("upload", ORDER, str(output))["id"], FILE)
                output.write_bytes(b"x" * 129)
                uploads = len([call for call in calls if call[0] == "POST" and call[1].endswith("/files")])
                cli("upload", ORDER, str(output), expected=1)
                self.assertEqual(uploads, len([call for call in calls if call[0] == "POST" and call[1].endswith("/files")]))
                cli("result", ORDER, "--text", "Finished", "--file-id", FILE, expected=1)
                self.assertEqual(len(submissions), 1)
                cli("result", ORDER, "--text", "Changed", "--file-id", FILE, expected=1)
                self.assertEqual(len(submissions), 1, "Uncertain result must keep its original payload")
                self.assertEqual(cli("result", ORDER, "--text", "Finished", "--file-id", FILE)["status"], "review")
                self.assertEqual(submissions[0], submissions[1])
                self.assertTrue(json.loads(saved.read_text())["terminal"])
                cli("claim", ORDER)
                self.assertNotEqual(claims[-1], claims[0], "A later execution requires a fresh claim ID")
                cli("cancelled", ORDER)
                cli("claim", ORDER)
                cli("failed", ORDER, "--error", "Worker stopped")
                for method, path, headers, payload in calls:
                    self.assertEqual(headers["Authorization"], f"Bearer {TOKEN}")
                    if (method == "POST" and not path.endswith("/claim")) or "/files/" in path:
                        self.assertEqual(headers["X-Axpace-Lease"], LEASE)
                    if isinstance(payload, dict) and not path.endswith("/claim"):
                        self.assertEqual(payload["run_id"], RUN)
                environment["AXPACE_URL"] = "http://remote.example"
                self.assertIn("HTTPS", cli("identity", expected=1)["error"])
        finally:
            server.shutdown()
            server.server_close()
            worker.join(timeout=2)


if __name__ == "__main__":
    unittest.main()
