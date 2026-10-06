"""Run with: python -m unittest discover -s tests -p test_openai_provider.py."""

import base64
import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

from axpace.openai_provider import MIB, OpenAIProvider, config_schema, validate_configuration


class Page:
    def __init__(self, rows):
        self.rows = rows

    async def __aiter__(self):
        for row in self.rows:
            yield row


def session(status="idle", actions=None, environment=None):
    return {"id": "sess_test", "status": status, "required_actions": actions or [],
            "environment": environment or {"type": "none"}, "usage": {"total_tokens": 2}}


class ProviderChecks(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.turns = []
        self.items = []
        self.artifacts = []
        self.recent_sessions = []
        self.sessions = SimpleNamespace(
            create=AsyncMock(return_value=session("in_progress")),
            retrieve=AsyncMock(return_value=session()),
            list=lambda *a, **k: Page(self.recent_sessions),
            delete=AsyncMock(return_value={"id": "sess_test", "deleted": True}),
            turns=SimpleNamespace(list=lambda *a, **k: Page(self.turns)),
            items=SimpleNamespace(list=lambda *a, **k: Page(self.items)),
            artifacts=SimpleNamespace(list=lambda *a, **k: Page(self.artifacts),
                                      content=AsyncMock(return_value=SimpleNamespace(content=b"report"))),
            events=SimpleNamespace(create=AsyncMock()),
        )
        self.client = SimpleNamespace(api_key="secret-test-key", close=AsyncMock(),
            beta=SimpleNamespace(agents=SimpleNamespace(sessions=self.sessions)),
            files=SimpleNamespace(create=AsyncMock(return_value=SimpleNamespace(id="file_test")), delete=AsyncMock()))
        with patch("axpace.openai_provider.AsyncOpenAI", return_value=self.client):
            self.provider = OpenAIProvider("secret-test-key")

    def test_sdk_validation_preserves_advanced_capabilities_and_rejects_typos(self):
        config = {"agent": {"model": "gpt-6-astra", "tools": [{"type": "web_search"},
            {"type": "function", "name": "lookup", "description": "Look up a record", "parameters": {"type": "object"}}],
            "multi_agent": {"enabled": True, "max_concurrent_subagents": 2}},
            "environment": {"type": "openai_hosted", "network": {"access": "disabled"}}}
        self.assertEqual(validate_configuration(config), config)
        self.assertIn("environment", config_schema()["properties"])
        for invalid in ({"agent": {"model": "x", "made_up": True}},
                        {"agent": {"model": "x", "tools": [{"type": "made_up"}]}},
                        {"agent": {"model": "x"}, "stream": True},
                        {"agent": {"model": "x"}, "environment": {"type": "self_hosted", "workspace_directory": "relative"}}):
            with self.assertRaises(ValueError):
                validate_configuration(invalid)

    async def test_initial_files_are_sent_before_input_and_large_files_use_files_api(self):
        result = await self.provider.create({"agent": {"model": "x"}}, "Read files",
            [("brief.txt", b"hello"), ("large.dat", b"x" * (5 * MIB + 1))])
        params = self.sessions.create.call_args.kwargs
        files = params["environment"]["files"]
        self.assertEqual(base64.b64decode(files[0]["data"]), b"hello")
        self.assertEqual(files[1]["file_id"], "file_test")
        self.assertEqual(params["stream"], False)
        self.assertEqual(result["input_file_ids"], ["file_test"])
        self.assertIsNone(result["turn_id"])
        self.client.files.delete.assert_not_awaited()  # Hosted startup may still be copying it.
        await self.provider.cleanup_input_files(result["input_file_ids"])
        self.client.files.delete.assert_awaited_once_with("file_test")

    async def test_rejects_secrets_paths_and_nonhosted_attachments(self):
        with self.assertRaises(ValueError):
            await self.provider.create({"agent": {"model": "x"}, "environment": {
                "type": "openai_hosted", "env": {"OPENAI_API_KEY": "secret-test-key"}}}, "Hi")
        for name in ("../brief.txt", "a/b", "a\\b", ".."):
            with self.assertRaises(ValueError):
                await self.provider.create({"agent": {"model": "x"}}, "Hi", [(name, b"hi")])
        with self.assertRaises(ValueError):
            await self.provider.create({"agent": {"model": "x"}, "environment": {"type": "none"}}, "Hi", [("a", b"a")])
        self.sessions.create.assert_not_awaited()

    async def test_idle_is_not_success_and_subagent_turns_do_not_complete_order(self):
        self.assertEqual((await self.provider.inspect("sess_test"))["status"], "unknown")
        self.turns = [{"id": "subturn", "subagent_id": "sub", "status": "completed"},
                      {"id": "main", "status": "failed", "error": {"code": "failure"}}]
        result = await self.provider.inspect("sess_test")
        self.assertEqual(result["status"], "failed")
        self.assertEqual(result["turn_id"], "main")
        self.assertEqual(result["error"], {"code": "failure"})

    async def test_completed_output_and_artifacts_belong_to_current_turn(self):
        self.sessions.retrieve.return_value = session(environment={"type": "openai_hosted", "id": "env"})
        self.turns = [{"id": "current", "status": "completed"}]
        self.items = [
            {"id": "old", "turn_id": "old", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "old answer"}]},
            {"id": "progress", "turn_id": "current", "type": "message", "phase": "commentary", "role": "assistant", "content": [{"type": "output_text", "text": "thinking"}]},
            {"id": "answer", "turn_id": "current", "type": "message", "phase": "final_answer", "role": "assistant", "content": [{"type": "output_text", "text": "new answer"}]},
            {"id": "call", "turn_id": "current", "type": "function_call", "arguments": {"password": "secret"}},
        ]
        self.artifacts = [{"id": "oldfile", "turn_id": "old"}, {"id": "newfile", "turn_id": "current", "path": "/workspace/outputs/report.txt"}]
        result = await self.provider.inspect("sess_test")
        self.assertEqual(result["output_text"], "new answer")
        self.assertEqual([a["id"] for a in result["artifacts"]], ["newfile"])
        self.assertNotIn("secret", str(result["events"]))
        self.assertEqual(await self.provider.download_artifact("sess_test", "newfile"), b"report")

    async def test_actions_require_input_and_cancel_submission_is_not_completion(self):
        action = {"type": "environment_connection", "environment_id": "env"}
        self.sessions.retrieve.return_value = session("requires_action", [action], {
            "type": "self_hosted", "id": "env", "remote_url": "wss://example.test"})
        self.assertEqual((await self.provider.inspect("sess_test"))["status"], "needs_input")
        await self.provider.cancel("sess_test")
        self.assertEqual(self.sessions.events.create.call_args.kwargs["events"][0]["type"], "agent.session.input.cancel")
        self.assertEqual((await self.provider.inspect("sess_test"))["status"], "needs_input")

    async def test_tool_result_and_continuation_support_persisted_idempotency(self):
        await self.provider.submit_tool_result("sess_test", "turn", "call", {"ok": True}, idempotency_key="logical-call")
        params = self.sessions.events.create.call_args.kwargs
        self.assertEqual(params["idempotency_key"], "logical-call")
        self.assertEqual(params["events"][0]["output"], '{"ok": true}')
        self.turns = [{"id": "old", "status": "completed"}]
        result = await self.provider.send_input("sess_test", "Continue", idempotency_key="logical-message")
        self.assertEqual(result["previous_turn_id"], "old")
        inspected = await self.provider.inspect("sess_test", after_turn_id=result["previous_turn_id"])
        self.assertEqual(inspected["status"], "running")
        self.assertIsNone(inspected["turn_id"])

    async def test_unknown_creation_can_be_found_without_starting_a_second_session(self):
        self.recent_sessions = [{"id": "other", "metadata": {}},
                                {"id": "found", "metadata": {"axpace_run_id": "run"}}]
        self.assertIsNone(await self.provider.find_session("run", max_sessions=1))
        self.assertEqual((await self.provider.find_session("run"))["session_id"], "found")
        self.sessions.create.assert_not_awaited()
        self.recent_sessions.append({"id": "duplicate", "metadata": {"axpace_run_id": "run"}})
        with self.assertRaises(ValueError):
            await self.provider.find_session("run")
        self.assertTrue((await self.provider.delete_session("sess_test"))["deleted"])


if __name__ == "__main__":
    unittest.main()
