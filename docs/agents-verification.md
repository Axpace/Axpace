# Agents API integration and verification

Verified on **2026-10-04**, using the public `openai` Python SDK **3.24.0** and
`client.beta.agents`. The existing environment API key was used with the user's
explicit permission for small live checks. It was neither printed nor persisted.

## Implemented contract

`backend/axpace/openai_provider.py` accepts the actual session-create settings:

```json
{
  "agent": {
    "model": "gpt-6-astra",
    "instructions": "Perform the requested work and verify the result.",
    "tools": [],
    "multi_agent": {"enabled": false}
  },
  "environment": {"type": "openai_hosted"}
}
```

`validate_configuration` and `config_schema` use the installed SDK's public
TypedDict contract through Pydantic. Unknown fields and invalid types are rejected;
all currently typed settings remain available in advanced configuration, including
saved agents, reasoning/output controls, function tools, MCP, web search, computer
use, tool search, programmatic tool calling, multi-agent, hosted skills/plugins,
templates, packages, startup commands, networks, files, and vault references.
Provider-specific permissions and model compatibility are still enforced by OpenAI.
Configuration and required actions are private creator data.

| Method | Result / responsibility |
| --- | --- |
| `create(config, input_text, files=None)` | Starts once with initial input and files. Returns `session_id`, `turn_id: null`, `status`, `input_file_ids`. Persist immediately. The API session creation response has no turn ID; inspect discovers it. |
| `inspect(session_id, after_turn_id=None)` | Returns status, latest primary `turn_id`, final `output_text`, pending `actions`, progress metadata in `events`, matching-turn `artifacts`, usage, error and private environment connection details. Subagent completion cannot complete the primary order. |
| `send_input(session_id, text, idempotency_key=...)` | Continues an idle session or steers active work. Persist its `previous_turn_id` and supply it to inspect until a new turn appears. |
| `submit_tool_result(...)` / `submit_action(...)` | Submit explicitly authorized function results, computer-use approval responses, or other SDK-typed session events. Never executes arbitrary functions in FastAPI. Persist one idempotency key per logical submission. |
| `cancel(session_id)` | Requests cancellation; does not confirm it. Keep inspecting the actual turn outcome. |
| `upload_input(...)` / `download_artifact(...)` | Hosted environment files and immutable session artifacts. Initial attachments go into create before the task starts. |
| `find_session(run_id)` | Reconciles uncertain creation by `metadata.axpace_run_id`, scanning at most 200 recent sessions because the API has no metadata filter. No match is not proof that creation failed; never automatically create again. Duplicate matches require manual reconciliation. |
| `cleanup_input_files(ids)` / `delete_session(id)` | After completion, persist/download artifacts, delete temporary Files API objects, and delete the idle session. Session deletion can return 409 while work/setup settles. |
| `safe_error(exc)` | Returns HTTP status and safe API error code without echoing request payloads or credentials. |

Root worker metadata identifies each Axpace run and order. Input files up to 5 MiB
each and 10 MiB combined use inline transfer; larger inputs use the Files API up
to 50 MiB each. Axpace storage defaults to 200 MiB per file so a published artifact
can use the full API per-artifact limit; this does not raise the 50 MiB Agents input
file limit. At most 50 initial files are accepted. Files API IDs must remain
available during asynchronous hosted setup. Retain them until the session is
ready/terminal and then call `cleanup_input_files`. An uncertain creation exception
exposes `axpace_input_file_ids` only for private reconciliation/cleanup; it must not
trigger a duplicate paid execution. Artifacts are scoped to the completed turn.

`self_hosted` creates an API session but does not provision compute. The returned
private environment ID and `remote_url` are for a creator's already prepared
`codex exec-server`, authenticated with a restricted environment key. The application
OpenAI key is never injected into that environment. A pending connection or approval
is `needs_input`, never falsely reported as running successfully. `none` has no
filesystem; self-hosted files use the creator's own filesystem/provider API.

## Executed checks

| Check | Result |
| --- | --- |
| Real `none` session, `gpt-6-astra`, tiny text task | **Passed**: canonical primary turn completed; session deleted. |
| Real hosted small sandbox, network disabled | **Passed**: executed a command writing `/workspace/outputs/axpace-check.txt`; downloaded the artifact for that turn and verified bytes exactly `AXPACE_OK\n`; session deleted. |
| Real Axpace provider function round trip, `none` | **Passed**: received pending `axpace_check`, submitted its actual turn/call IDs with an idempotency key, resumed, and verified final text exactly `AXPACE_CONNECTED`; session deleted. |
| Local adapter checks | **Passed**: SDK configuration, unknown fields, private secrets, file limits/paths, initial file transfer, primary-vs-subagent outcomes, idle-vs-completed distinction, turn-specific output/artifacts, pending self-hosted action, cancellation submission, continuation/idempotency and uncertain-create reconciliation. |

All three live test sessions were deleted successfully. No test files or hosted
sessions were intentionally retained. Provider close alone does not delete a
session: production/order cleanup is explicit so delivery files can be saved first.

Run the local checks from `backend`:

```bash
.venv/bin/python -m unittest discover -s tests -p test_openai_provider.py -v
```

## Not yet live-verified

MCP connections, web-search sources, computer-use approval/authentication flows,
skills/plugins, environment templates, custom packages/setup commands, vault-backed
credentials, multi-agent delegation, self-hosted executors, follow-up steering and
mid-execution cancellation are supported at the typed configuration/event boundary
but **not marked as live-verified**. Some require creator-provided credentials,
resources or extra execution budget. Cloud Supabase is separately deferred at the
user's instruction. Successful sandbox/text/function checks do not prove every
tool or every account's model access works.

Official contract references:

- [Agents API overview](https://developers.openai.com/api/docs/guides/agents-api/overview)
- [Configuration](https://developers.openai.com/api/docs/guides/agents-api/configuration)
- [Session lifecycle](https://developers.openai.com/api/docs/guides/agents-api/sessions)
- [Function tools](https://developers.openai.com/api/docs/guides/agents-api/tools/functions)
- [Files, artifacts and limits](https://developers.openai.com/api/docs/guides/agents-api/environments/files)
- [Self-hosted environments](https://developers.openai.com/api/docs/guides/agents-api/environments/self-hosted)
- [Public Python SDK](https://github.com/openai/openai-python)
