# Axpace connection protocol v1

Base URL: `${AXPACE_URL}/api/v1/connector`. All endpoints require `Authorization: Bearer ${AXPACE_TOKEN}`. Store this connection-specific token in the host's secret environment. JSON endpoints use `Content-Type: application/json`. The server's FastAPI `/docs` and `/openapi.json` describe the installed version.

The token is scoped to one creator connection, not the creator's entire account. Revoke it in creator settings when retiring the connection. Use HTTPS outside loopback; localhost means the machine running this CLI, not the creator's browser or another machine.

## Endpoints

| Method and path | Request | Response / behavior |
|---|---|---|
| `GET /identity` | — | `{connection_id, creator_id, name, max_file_bytes?}`; also verifies the token |
| `GET /jobs` | — | Queued orders assigned to this connection; listing does not claim them |
| `POST /jobs/{order_id}/claim` | `{claim_id: UUID}` | `{order, run: {id, ...}, lease_token}`; atomic claim, identical `claim_id` recovers the same run and lease |
| `POST /jobs/{order_id}/heartbeat` | `{run_id, progress?: 0..100, message?: string}` | `{cancel_requested: boolean, ...}` |
| `POST /jobs/{order_id}/result` | `{run_id, submission_id: UUID, text: string, file_ids: UUID[]}` | Records a delivery once; identical submission retries return the existing outcome |
| `POST /jobs/{order_id}/cancelled` | `{run_id}` | Acknowledges that the underlying work actually stopped |
| `POST /jobs/{order_id}/failed` | `{run_id, error: string}` | Records a terminal error without scheduling an automatic retry |
| `POST /files` | Multipart `order_id`, `run_id`, `file` | `{id, name, ...}`; upload cap is `identity.max_file_bytes`, default 200 MiB |
| `GET /jobs/{order_id}/files/{file_id}` | — | Authorized order input bytes; caller chooses the destination filename |

After claiming, send `X-Axpace-Lease: LEASE_TOKEN` on heartbeat, result, cancelled, failed, file upload, and file download. A lease is specific to the claimed run. The request's order, run, connection, and lease must match; possession of an unrelated file UUID does not grant access. File uploads become delivery attachments only when their IDs are submitted in the result.

Job data contains the customer's request, the order's frozen service settings, and authorized input file IDs. Product edits after purchase must not change this job's agreed behavior. Keep `order.id` as the order identifier and `run.id` as the execution identifier.

## CLI examples

The environment is configured by the host; these commands intentionally contain no credentials. Replace IDs with the values returned by Axpace.

```sh
python scripts/axpace.py identity
python scripts/axpace.py jobs
python scripts/axpace.py claim ORDER_ID
python scripts/axpace.py download ORDER_ID INPUT_FILE_ID ./input.pdf
python scripts/axpace.py heartbeat ORDER_ID --progress 25 --message 'Research complete'
python scripts/axpace.py upload ORDER_ID ./report.pdf
python scripts/axpace.py result ORDER_ID --text-file ./summary.txt --file-id OUTPUT_FILE_ID
```

Result text can use `--text` for a short literal. Prefer `--text-file` for customer material to avoid shell expansion and quoting mistakes. `--file-id` is repeatable. `failed ORDER_ID --error MESSAGE` reports failure; `cancelled ORDER_ID` confirms stopped work.

The CLI prints JSON to stdout, errors to stderr, and uses exit codes 0/1 (argument errors use 2). Credentials and lease values are redacted. It uses only the Python 3.10+ standard library and makes outbound HTTP requests; it neither hosts an API nor schedules work.

## Private state and recovery

`AXPACE_STATE_DIR` or `--state-dir` selects the local state root, default `~/.local/state/axpace`. The CLI scopes state by server URL, connection identity, and order. POSIX directories use mode `0700`, files mode `0600`; on other systems place the state directory in an account-private location protected by the host's access controls. Do not share or package state files. Do not run concurrent mutating commands for the same order.

- A claim UUID is saved **before** sending. If the response is lost, repeat `claim ORDER_ID`; the same identifier is sent. After a confirmed terminal result/failure/cancellation, the next claim creates a new identifier for an authorized revision or retry.
- A replay may return an already terminal run with HTTP 200. Start new work only when the returned run is `starting`/`running` and the order is `running`; a terminal replay confirms past execution and must not trigger work again.
- A result UUID and payload digest are saved **before** submitting. Repeat the unchanged result command after an uncertain response. Changing the payload while recovering a submission is rejected locally. A recovered submission must not execute the customer's task again.
- `--claim-id` and `--submission-id` can supply a previously recorded UUID for controlled recovery. Keep the original state directory. If the lease is lost, repeat the claim using its original ID; if both state and ID are lost, ask the creator to reconcile the run instead of trying to claim or execute blindly.
- GET transport failures may be retried at most twice. POST requests are never retried automatically. Redirects are rejected to prevent sending credentials to an unexpected endpoint.
- Uploads have no idempotency key. If an upload response is lost, reconcile its server-side file record before uploading again. Never submit an unknown or another order's file ID.
- Connection loss must not trigger automatic reassignment or re-execution. Resume the saved run and heartbeat when connectivity returns. The server marks a stale connection for attention; a valid existing lease heartbeat can recover it from `unknown`. A rejected lease or terminal run requires reconciliation, not a new claim. Cancellation requests remain effective during recovery.

The server enforces two simultaneous automatic executions per creator and thirty starts per Asia/Seoul calendar day, including retries and revisions. Work exceeding 60 minutes receives a cancellation request; creator review time does not count. The agent checks cancellation at each heartbeat and before starting another substantial action. A cancellation request is distinct from confirmed stopped work.

## Errors

Handle the HTTP status and structured server detail; do not depend on human-readable wording. Authentication/authorization failures require a valid, appropriately scoped token or lease. Missing resources may also mask resources outside the connection's scope. Conflict responses mean the job state or idempotency identifier no longer permits the requested action; inspect state before continuing. Limit errors require waiting or creator action. Validation and file-size errors require correcting the request. Server and transport errors leave mutations uncertain; reconcile the existing operation before repeating it.

Never expose raw credentials or private state when reporting errors. A successful result submission may transition to creator review rather than immediate customer delivery; the agent cannot approve that review itself.
