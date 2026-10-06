"""Thin, server-only adapter for the public OpenAI Agents API.

Configurations and required actions are private creator data. Never expose them
in the public gallery or buyer activity feed. No function code runs in this API
process: creators (or their connected agents) explicitly return tool results.
"""

from __future__ import annotations

import base64
import json
from pathlib import PurePosixPath
from typing import Any

from openai import APIConnectionError, APIStatusError, AsyncOpenAI
from openai.types.beta.agent_session_input_param import AgentSessionInputParam
from openai.types.beta.agents.session_create_params import SessionCreateParamsNonStreaming
from pydantic import TypeAdapter, ValidationError

MIB = 1024 * 1024
_CONFIG = TypeAdapter(SessionCreateParamsNonStreaming)
_EVENT = TypeAdapter(AgentSessionInputParam)


def _validate(adapter: TypeAdapter, value: dict) -> dict:
    payload = value
    string_output = adapter is _EVENT and value.get("type") == "agent.session.input.tool_result" and isinstance(value.get("output"), str)
    if string_output:
        # SDK type is Iterable[content] | str; Pydantic otherwise chooses the
        # lazy iterable branch for strings and rejects them during serialization.
        payload = {key: item for key, item in value.items() if key != "output"}
    try:
        encoded = json.dumps(payload, ensure_ascii=False, allow_nan=False)
        parsed = adapter.validate_json(encoded, strict=True)
        result = adapter.dump_python(parsed, mode="json")
    except (TypeError, ValueError, ValidationError) as exc:
        # Pydantic's default errors include input values, including credentials.
        if isinstance(exc, ValidationError):
            fields = ", ".join(".".join(map(str, item["loc"])) for item in exc.errors())
            raise ValueError(f"Invalid Agents API configuration/event fields: {fields}") from None
        raise ValueError("Agents API configuration/event must contain valid JSON values.") from None
    if string_output:
        result["output"] = value["output"]
    if result != value:
        raise ValueError("Unrecognized Agents API fields; use the installed SDK configuration schema.")
    return result


def config_schema() -> dict:
    """The installed SDK is the schema source, including advanced capabilities."""
    return _CONFIG.json_schema()


def safe_error(exc: Exception) -> str:
    """A log/UI-safe diagnostic that cannot echo submitted tool credentials."""
    if isinstance(exc, APIStatusError):
        code = getattr(exc, "code", None)
        code = code if isinstance(code, str) and code.replace("_", "").isalnum() else type(exc).__name__
        return f"OpenAI HTTP {exc.status_code}: {code}. Check API access, model permissions and configuration."
    if isinstance(exc, APIConnectionError):
        return "OpenAI connection failed; submission outcome may be unknown. Reconcile before retrying."
    if isinstance(exc, ValueError):
        return str(exc)  # Adapter validation errors deliberately omit input values.
    return f"OpenAI operation failed ({type(exc).__name__})."


def validate_configuration(config: dict) -> dict:
    if not isinstance(config, dict):
        raise ValueError("Agent configuration must be a JSON object.")
    if set(config) & {"input", "stream"}:
        raise ValueError("input and stream are managed by Axpace, not saved in agent configuration.")
    config = {"environment": {"type": "openai_hosted"}, **config}
    result = _validate(_CONFIG, config)
    agent = result.get("agent") or {}
    if not result.get("agent_id") and not agent.get("model", "").strip():
        raise ValueError("Set agent.model or a saved agent_id.")
    if len(json.dumps(agent, ensure_ascii=False).encode()) >= 4 * MIB:
        raise ValueError("Agent instructions and tools must fit below the 4 MiB API limit.")
    env = result["environment"]
    if env["type"] == "self_hosted" and not PurePosixPath(env["workspace_directory"]).is_absolute():
        raise ValueError("Self-hosted workspace_directory must be an absolute POSIX path.")
    files = env.get("files") or []
    if len(files) > 50:
        raise ValueError("The API accepts at most 50 initial files.")
    inline_size = 0
    for file in files:
        path = PurePosixPath(file["path"])
        if not path.is_absolute() or not path.is_relative_to("/workspace") or ".." in path.parts:
            raise ValueError("Input files must use paths inside /workspace.")
        if file["type"] == "inline":
            try:
                size = len(base64.b64decode(file["data"], validate=True))
            except (ValueError, TypeError):
                raise ValueError("Inline input files must contain valid base64 data.") from None
            if size > 5 * MIB:
                raise ValueError("Inline input files are limited to 5 MiB each.")
            inline_size += size
    if inline_size > 10 * MIB:
        raise ValueError("Initial inline files are limited to 10 MiB combined.")
    return result


def _json(value: Any) -> dict:
    return value if isinstance(value, dict) else value.model_dump(mode="json")


class OpenAIProvider:
    def __init__(self, api_key: str):
        # A timed-out creation might have succeeded. The worker must reconcile,
        # never let SDK retries start another paid session behind its back.
        self.client = AsyncOpenAI(api_key=api_key, max_retries=0, timeout=30)

    async def close(self) -> None:
        await self.client.close()

    async def delete_session(self, session_id: str) -> dict:
        """Download artifacts first. A 409 means cleanup still needs retrying."""
        return _json(await self.client.beta.agents.sessions.delete(session_id))

    async def find_session(self, run_id: str, *, max_sessions: int = 200) -> dict | None:
        """Reconcile an uncertain creation; absence never authorizes a retry."""
        matches = []
        # ponytail: API has no metadata filter; scan 200 recent sessions. Add a
        # reconciler with a saved cursor when this project exceeds that volume.
        count = 0
        async for item in self.client.beta.agents.sessions.list(order="desc", limit=100):
            session = _json(item)
            if (session.get("metadata") or {}).get("axpace_run_id") == run_id:
                matches.append(session)
            count += 1
            if count >= max_sessions:
                break
        if len(matches) > 1:
            raise ValueError("Multiple OpenAI sessions match this run; manual reconciliation is required.")
        if not matches:
            return None
        session = matches[0]
        return {"session_id": session["id"], "turn_id": None, "status": "running"}

    async def create(self, config: dict, input_text: str, files: list[tuple[str, bytes]] | None = None) -> dict:
        params = validate_configuration(config)
        if self.client.api_key in json.dumps(params):
            raise ValueError("The application API key must never be placed in agent configuration or its environment.")
        if not input_text.strip():
            raise ValueError("Initial agent input cannot be empty.")
        schema = ((params.get("agent") or {}).get("text") or {}).get("format")
        if len(json.dumps([input_text, schema], ensure_ascii=False).encode()) >= 4 * MIB:
            raise ValueError("Agent input and output schema must fit below 4 MiB.")
        env = params["environment"]
        input_file_ids = []
        if files:
            if env["type"] != "openai_hosted":
                raise ValueError("Order attachments require openai_hosted; self_hosted uses its own filesystem.")
            initial = list(env.get("files") or [])
            if len(initial) + len(files) > 50:
                raise ValueError("The API accepts at most 50 initial files.")
            for name, data in files:
                self._check_file(name, data)
            inline_size = sum(len(base64.b64decode(f["data"])) for f in initial if f["type"] == "inline")
            try:
                for name, data in files:
                    path = f"/workspace/inputs/{name}"
                    if any(f["path"] == path for f in initial):
                        raise ValueError("Order input filenames must be unique within the environment.")
                    if len(data) <= 5 * MIB and inline_size + len(data) <= 10 * MIB:
                        initial.append({"type": "inline", "path": path, "data": base64.b64encode(data).decode("ascii")})
                        inline_size += len(data)
                    else:
                        uploaded = await self.client.files.create(file=(name, data), purpose="user_data")
                        input_file_ids.append(uploaded.id)
                        initial.append({"type": "file_id", "path": path, "file_id": uploaded.id})
            except Exception:
                await self.cleanup_input_files(input_file_ids)
                raise
            env["files"] = initial
            input_text += "\n\nInput files are available under /workspace/inputs. Write deliverable files under /workspace/outputs."
        try:
            session = _json(await self.client.beta.agents.sessions.create(
                **params, input=input_text, stream=False,
            ))
        except APIStatusError as exc:
            if 400 <= exc.status_code < 500 and exc.status_code not in (408, 409):
                await self.cleanup_input_files(input_file_ids)
            # Unknown outcomes retain input files: an accepted session may still
            # be provisioning. IDs are attached privately for reconciliation.
            exc.axpace_input_file_ids = input_file_ids
            raise
        except Exception as exc:
            exc.axpace_input_file_ids = input_file_ids
            raise
        # Return the ID immediately so the caller can persist it before polling.
        return {
            "session_id": session["id"], "turn_id": None,
            "input_file_ids": input_file_ids,
            "status": "failed" if session["status"] == "failed" else (
                "needs_input" if session.get("required_actions") else "running"
            ),
        }

    async def _last_turn(self, session_id: str) -> dict | None:
        async for turn in self.client.beta.agents.sessions.turns.list(session_id, order="desc", limit=100):
            value = _json(turn)
            if not value.get("subagent_id"):
                return value
        return None

    async def inspect(self, session_id: str, *, after_turn_id: str | None = None) -> dict:
        sessions = self.client.beta.agents.sessions
        session = _json(await sessions.retrieve(session_id))
        turn = await self._last_turn(session_id)
        if turn and turn["id"] == after_turn_id:
            turn = None  # A submitted continuation has not created its next turn yet.
        turn_id = turn["id"] if turn else None
        status = "unknown"
        if session["status"] == "failed":
            status = "failed"
        elif session.get("required_actions"):
            status = "needs_input"
        elif session["status"] == "in_progress":
            status = "running"
        elif turn:
            status = {
                "completed": "completed", "failed": "failed", "cancelled": "cancelled",
                "queued": "running", "in_progress": "running", "waiting": "needs_input",
            }.get(turn["status"], "unknown")
        elif after_turn_id:
            status = "running"

        # Items and turns are persisted; live event streams have no replay.
        # ponytail: poll full item history; add persisted cursors if long-session
        # traffic makes repeated reads material.
        items = []
        if turn_id:
            async for item in sessions.items.list(session_id, order="asc", limit=100):
                value = _json(item)
                if value.get("turn_id") == turn_id:
                    items.append(value)
        messages = [item for item in items if item.get("type") == "message" and item.get("role") == "assistant"]
        final_messages = [item for item in messages if item.get("phase") == "final_answer"]
        output = "\n".join(
            content["text"]
            for item in final_messages or messages
            for content in item.get("content", []) if content.get("type") == "output_text"
        )
        artifacts = []
        if session["environment"]["type"] == "openai_hosted" and turn_id:
            async for artifact in sessions.artifacts.list(session_id, limit=100):
                value = _json(artifact)
                if value.get("turn_id") == turn_id:
                    artifacts.append(value)
        # Only progress metadata belongs in the generic event log. Arguments,
        # command output and authentication form values may contain secrets.
        events = [{k: item[k] for k in ("id", "type", "turn_id", "status") if k in item} for item in items]
        env = session["environment"]
        return {
            "session_id": session_id, "turn_id": turn_id, "status": status,
            "output_text": output, "actions": session.get("required_actions", []),
            "events": events, "artifacts": artifacts,
            "usage": (turn or {}).get("usage") or session.get("usage"),
            "error": session.get("error") or (turn or {}).get("error"),
            # For creator-only executor instructions; contains no application key.
            "environment": {k: env[k] for k in ("type", "id", "remote_url", "workspace_directory") if k in env},
        }

    async def submit_action(self, session_id: str, event: dict, *, idempotency_key: str | None = None) -> None:
        validated = _validate(_EVENT, event)
        if len(json.dumps(validated, ensure_ascii=False).encode()) >= 4 * MIB:
            raise ValueError("Agent input events must fit below 4 MiB.")
        options = {"idempotency_key": idempotency_key} if idempotency_key else {}
        await self.client.beta.agents.sessions.events.create(session_id, events=[validated], **options)

    async def send_input(self, session_id: str, text: str, *, idempotency_key: str | None = None) -> dict:
        if not text.strip():
            raise ValueError("Agent input cannot be empty.")
        session = _json(await self.client.beta.agents.sessions.retrieve(session_id))
        previous = await self._last_turn(session_id) if session["status"] == "idle" else None
        await self.submit_action(session_id, {
            "type": "agent.session.input.message",
            "input": [{"role": "user", "content": [{"type": "input_text", "text": text}]}],
        }, idempotency_key=idempotency_key)
        return {"previous_turn_id": previous["id"] if previous else None, "status": "running"}

    async def submit_tool_result(self, session_id: str, turn_id: str, call_id: str, output: Any,
                                 *, success: bool = True, idempotency_key: str | None = None) -> None:
        result = {"type": "agent.session.input.tool_result", "turn_id": turn_id, "call_id": call_id, "success": success}
        if success:
            result["output"] = output if isinstance(output, (str, list)) else json.dumps(output, ensure_ascii=False)
        else:
            result["error"] = str(output)
        await self.submit_action(session_id, result, idempotency_key=idempotency_key)

    async def cancel(self, session_id: str) -> None:
        # Submission is not confirmation; inspect the turn until cancelled.
        await self.submit_action(session_id, {"type": "agent.session.input.cancel"})

    async def upload_input(self, session_id: str, filename: str, data: bytes) -> dict:
        self._check_file(filename, data)
        session = _json(await self.client.beta.agents.sessions.retrieve(session_id))
        env = session["environment"]
        if env["type"] != "openai_hosted":
            raise ValueError("Environment file upload requires openai_hosted; self_hosted uses its own filesystem.")
        params = {"path": f"/workspace/inputs/{filename}"}
        uploaded_id = None
        try:
            if len(data) <= 5 * MIB:
                params.update(type="inline", data=base64.b64encode(data).decode("ascii"))
            else:
                uploaded = await self.client.files.create(file=(filename, data), purpose="user_data")
                uploaded_id = uploaded.id
                params.update(type="file_id", file_id=uploaded_id)
            return _json(await self.client.beta.agents.environments.files.create(env["id"], **params))
        finally:
            if uploaded_id:
                await self.client.files.delete(uploaded_id)

    @staticmethod
    def _check_file(filename: str, data: bytes) -> None:
        if not filename or filename in (".", "..") or "/" in filename or "\\" in filename or "\0" in filename:
            raise ValueError("Use a plain filename without directory components.")
        if len(data) > 50 * MIB:
            raise ValueError("The environment Files API accepts files up to 50 MiB.")

    async def cleanup_input_files(self, file_ids: list[str]) -> None:
        """Call after the session finishes provisioning/running, never mid-setup."""
        for file_id in file_ids:
            await self.client.files.delete(file_id)

    async def download_artifact(self, session_id: str, artifact_id: str) -> bytes:
        result = await self.client.beta.agents.sessions.artifacts.content(artifact_id, session_id=session_id)
        return result.content
