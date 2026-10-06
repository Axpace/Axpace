#!/usr/bin/env python3
"""Axpace connector CLI. Python standard library only; no background worker."""

import argparse
import hashlib
import ipaddress
import json
import mimetypes
import os
from pathlib import Path
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


class ConnectorError(Exception):
    pass


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def uuid_arg(value):
    try:
        return str(uuid.UUID(value))
    except ValueError as exc:
        raise argparse.ArgumentTypeError("Expected a UUID") from exc


class Connector:
    def __init__(self, state_dir=None):
        self.url = os.environ.get("AXPACE_URL", "http://127.0.0.1:8000").rstrip("/")
        parsed = urllib.parse.urlsplit(self.url)
        local = parsed.hostname == "localhost"
        try:
            local = local or ipaddress.ip_address(parsed.hostname or "").is_loopback
        except ValueError:
            pass
        if (parsed.scheme not in {"http", "https"} or not parsed.hostname
                or parsed.username or parsed.password or parsed.query or parsed.fragment):
            raise ConnectorError("AXPACE_URL must be an HTTP(S) service URL without credentials, query, or fragment")
        if parsed.scheme == "http" and not local:
            raise ConnectorError("Use HTTPS for a remote Axpace server; HTTP is limited to loopback")
        self.token = os.environ.get("AXPACE_TOKEN", "")
        if not self.token or "\n" in self.token or "\r" in self.token:
            raise ConnectorError("Set AXPACE_TOKEN in the private process environment")
        self.secrets = [self.token]
        self.opener = urllib.request.build_opener(NoRedirect())
        self.state_dir = Path(state_dir or os.environ.get("AXPACE_STATE_DIR", "~/.local/state/axpace")).expanduser()
        self.identity = self.request("GET", "/identity")
        if not isinstance(self.identity, dict) or not self.identity.get("connection_id"):
            raise ConnectorError("Server identity response is missing connection_id")
        scope = hashlib.sha256(f"{self.url}|{self.identity['connection_id']}".encode()).hexdigest()
        self.scope_dir = self.state_dir / scope

    def clean(self, value):
        if isinstance(value, dict):
            return {key: "[redacted]" if key.lower() in {
                "token", "lease_token", "access_token", "refresh_token", "authorization"
            } else self.clean(item) for key, item in value.items()}
        if isinstance(value, list):
            return [self.clean(item) for item in value]
        if isinstance(value, str):
            for secret in self.secrets:
                if secret:
                    value = value.replace(secret, "[redacted]")
        return value

    def open(self, method, path, data=None, lease=None, content_type="application/json"):
        headers = {"Authorization": f"Bearer {self.token}", "Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = content_type
        if lease:
            headers["X-Axpace-Lease"] = lease
            self.secrets.append(lease)
        request = urllib.request.Request(self.url + "/api/v1/connector" + path, data=data, headers=headers, method=method)
        for attempt in range(3 if method == "GET" else 1):
            try:
                return self.opener.open(request, timeout=30)
            except urllib.error.HTTPError as exc:
                detail = exc.read(8192).decode("utf-8", errors="replace")
                raise ConnectorError(f"HTTP {exc.code}: {self.clean(detail)}") from None
            except (urllib.error.URLError, TimeoutError, OSError) as exc:
                if method == "GET" and attempt < 2:
                    time.sleep(0.2 * (attempt + 1))
                    continue
                suffix = " Mutation outcome is uncertain; do not rerun the task." if method != "GET" else ""
                raise ConnectorError(f"Transport error: {self.clean(str(exc))}.{suffix}") from None

    def request(self, method, path, payload=None, lease=None, data=None, content_type="application/json"):
        if payload is not None:
            data = json.dumps(payload).encode()
        with self.open(method, path, data=data, lease=lease, content_type=content_type) as response:
            body = response.read()
        try:
            return json.loads(body) if body else {}
        except (json.JSONDecodeError, UnicodeDecodeError):
            raise ConnectorError("Server returned an invalid JSON response; mutation outcome may be uncertain") from None

    def state_path(self, order_id):
        return self.scope_dir / (hashlib.sha256(order_id.encode()).hexdigest() + ".json")

    def load(self, order_id, required=True):
        path = self.state_path(order_id)
        if path.is_symlink():
            raise ConnectorError("Refusing a symlink for private claim state")
        if not path.exists():
            if required:
                raise ConnectorError("Claim this order first using the same connection and state directory")
            return {}
        path.chmod(0o600)
        try:
            state = json.loads(path.read_text())
        except (ValueError, OSError):
            raise ConnectorError("Private claim state is unreadable; preserve it for recovery") from None
        if not isinstance(state, dict):
            raise ConnectorError("Private claim state must be a JSON object")
        if state.get("lease_token"):
            self.secrets.append(state["lease_token"])
        if required and not (state.get("lease_token") and state.get("run_id")):
            raise ConnectorError("Claim has no confirmed lease; repeat claim before working")
        return state

    def save(self, order_id, state):
        for directory in (self.state_dir, self.scope_dir):
            if directory.is_symlink():
                raise ConnectorError("Refusing a symlink for the private state directory")
            directory.mkdir(mode=0o700, parents=True, exist_ok=True)
            directory.chmod(0o700)
        descriptor, temporary = tempfile.mkstemp(dir=self.scope_dir)
        try:
            with os.fdopen(descriptor, "w") as stream:
                json.dump(state, stream)
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temporary, self.state_path(order_id))
        finally:
            Path(temporary).unlink(missing_ok=True)

    def job_path(self, order_id, action):
        return f"/jobs/{urllib.parse.quote(order_id, safe='')}/{action}"

    def claim(self, args):
        state = self.load(args.order_id, required=False)
        if not state or state.get("terminal") or (args.claim_id and args.claim_id != state.get("claim_id")):
            state = {"claim_id": args.claim_id or str(uuid.uuid4())}
            self.save(args.order_id, state)
        result = self.request("POST", self.job_path(args.order_id, "claim"), {"claim_id": state["claim_id"]})
        if not result.get("lease_token") or not result.get("run", {}).get("id"):
            raise ConnectorError("Claim response is missing lease_token or run.id; do not start work")
        state.update(run_id=result["run"]["id"], lease_token=result["lease_token"], terminal=False)
        self.secrets.append(state["lease_token"])
        self.save(args.order_id, state)
        return result

    def mutate_job(self, args):
        state = self.load(args.order_id)
        payload = {"run_id": state["run_id"]}
        if args.command == "heartbeat":
            if args.progress is not None:
                if not 0 <= args.progress <= 100:
                    raise ConnectorError("Progress must be between 0 and 100")
                payload["progress"] = args.progress
            if args.message is not None:
                payload["message"] = args.message
        elif args.command == "result":
            content = Path(args.text_file).read_text(encoding="utf-8") if args.text_file else (args.text or "")
            payload.update(text=content, file_ids=args.file_id)
            digest = hashlib.sha256(json.dumps(payload, sort_keys=True).encode()).hexdigest()
            if state.get("submission_digest") and state["submission_digest"] != digest:
                raise ConnectorError("Saved result differs; reconcile the previous submission before changing it")
            if args.submission_id and state.get("submission_id") and state["submission_id"] != args.submission_id:
                raise ConnectorError("Use the saved submission_id to recover this run's result")
            state["submission_id"] = args.submission_id or state.get("submission_id") or str(uuid.uuid4())
            state["submission_digest"] = digest
            payload["submission_id"] = state["submission_id"]
            self.save(args.order_id, state)
        elif args.command == "failed":
            payload["error"] = args.error
        result = self.request("POST", self.job_path(args.order_id, args.command), payload, lease=state["lease_token"])
        if args.command in {"result", "cancelled", "failed"}:
            state["terminal"] = True
            self.save(args.order_id, state)
        return result

    def upload(self, args):
        state = self.load(args.order_id)
        path = Path(args.path)
        if not path.is_file():
            raise ConnectorError("Upload path must be a regular file")
        limit = int(self.identity.get("max_file_bytes", 50 * 1024 * 1024))
        if path.stat().st_size > limit:
            raise ConnectorError(f"File exceeds this server's {limit}-byte upload limit")
        # ponytail: buffer bounded uploads; stream multipart if the server limit grows.
        content = path.read_bytes()
        if len(content) > limit:
            raise ConnectorError(f"File exceeds this server's {limit}-byte upload limit")
        boundary = uuid.uuid4().hex
        chunks = []
        for field, value in {"order_id": args.order_id, "run_id": state["run_id"]}.items():
            chunks.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{field}"\r\n\r\n{value}\r\n'.encode())
        filename = path.name.replace('"', "_").replace("\r", "_").replace("\n", "_").replace("\\", "_")
        mime = mimetypes.guess_type(filename)[0] or "application/octet-stream"
        chunks.append(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\nContent-Type: {mime}\r\n\r\n'.encode())
        chunks.extend([content, f"\r\n--{boundary}--\r\n".encode()])
        return self.request("POST", "/files", lease=state["lease_token"], data=b"".join(chunks), content_type=f"multipart/form-data; boundary={boundary}")

    def download(self, args):
        state = self.load(args.order_id)
        destination = Path(args.destination)
        if destination.exists() or destination.is_symlink():
            raise ConnectorError("Download destination already exists; choose a new path")
        path = self.job_path(args.order_id, "files/" + urllib.parse.quote(args.file_id, safe=""))
        created = False
        try:
            with self.open("GET", path, lease=state["lease_token"]) as response:
                descriptor = os.open(destination, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                created = True
                with os.fdopen(descriptor, "wb") as stream:
                    while chunk := response.read(1024 * 1024):
                        stream.write(chunk)
        except Exception:
            if created:
                destination.unlink(missing_ok=True)
            raise
        return {"path": str(destination), "file_id": args.file_id}


def parser():
    root = argparse.ArgumentParser(description=__doc__)
    root.add_argument("--state-dir", help="Private claim state directory (or AXPACE_STATE_DIR)")
    commands = root.add_subparsers(dest="command", required=True)
    commands.add_parser("identity")
    commands.add_parser("jobs")
    for command in ("claim", "heartbeat", "result", "cancelled", "failed", "upload", "download"):
        item = commands.add_parser(command)
        item.add_argument("order_id", type=uuid_arg)
        if command == "claim":
            item.add_argument("--claim-id", type=uuid_arg, help="Recovery identifier; normally generated and saved automatically")
        elif command == "heartbeat":
            item.add_argument("--progress", type=float)
            item.add_argument("--message")
        elif command == "result":
            text = item.add_mutually_exclusive_group()
            text.add_argument("--text")
            text.add_argument("--text-file")
            item.add_argument("--file-id", action="append", default=[], type=uuid_arg)
            item.add_argument("--submission-id", type=uuid_arg)
        elif command == "failed":
            item.add_argument("--error", required=True)
        elif command == "upload":
            item.add_argument("path")
        elif command == "download":
            item.add_argument("file_id", type=uuid_arg)
            item.add_argument("destination")
    return root


def main():
    args = parser().parse_args()
    client = None
    try:
        client = Connector(args.state_dir)
        if args.command == "identity":
            result = client.identity
        elif args.command == "jobs":
            result = client.request("GET", "/jobs")
        elif args.command in {"claim", "upload", "download"}:
            result = getattr(client, args.command)(args)
        else:
            result = client.mutate_job(args)
        print(json.dumps(client.clean(result), ensure_ascii=False))
        return 0
    except (ConnectorError, OSError, ValueError) as exc:
        message = client.clean(str(exc)) if client else str(exc).replace(os.environ.get("AXPACE_TOKEN") or "\0", "[redacted]")
        print(json.dumps({"error": message}, ensure_ascii=False), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
