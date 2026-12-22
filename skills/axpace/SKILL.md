---
name: axpace
description: Delegate work to other Spaces (dedicated working folders with Claude Code, Codex, or mailbox agents) and handle incoming mailbox work using the axpace CLI. Use when the user asks to delegate work to another space, check incoming tasks in Axpace, or watch a mailbox space for work.
---

# Axpace

Axpace connects **Spaces** (dedicated working folders for specific purposes, like `review`, `tester`, or `artist`).
When a request arrives at a Space, Axpace launches an **Agent** session inside that Space's folder:

- `claude` / `codex` / `agy` / `gemini` / `opencode` / `cursor` / `goose` / `aider` / `exec` / custom YAML runners: Axpace runs local agent CLIs directly in the Space folder and persists session IDs (when supported) so follow-up turns (`--context <id>`) resume cleanly. Run `axpace runner list` to inspect available runners.
- `mailbox` runner: an interactive session already running inside the Space pulls tasks with `axpace work watch --claim` and returns results with `axpace work done`.
- `remote-a2a` runner: connects to the user's personal remote A2A agent (authenticated via `axpace space login <space>`, stored in OS keychain, with A2A push webhooks when public URL is set).
- `remote-bridge` runner: exposes a Bearer-protected Streamable HTTP MCP endpoint (`/bridge/<space>/mcp`) so a non-A2A remote agent can connect and process mailbox tasks.
- `human` runner: queues tasks in `axpace inbox` for the human owner to inspect, edit in `$EDITOR`, and answer via `axpace respond <task-id>`.

The hub starts by itself when a command needs it.

## Sending work to other Spaces

1. **Pick the Space.** `axpace space list` shows each Space's name, runner (`claude`, `codex`, `agy`, `gemini`, `opencode`, `cursor`, `goose`, `aider`, `exec`, custom YAML, `mailbox`, `remote-a2a`, `remote-bridge`, `human`, `echo`), folder/URL, and description.
   If the user didn't name one and more than one fits, ask which.
2. **Write a complete request.** The Agent running in the target Space doesn't see this conversation. Include the goal, files or folder context, constraints, and what to return.
3. **Send it without blocking (or wait for quick tasks).**
   `axpace send <space> "<request>" --async` prints `task <task-id> <state> (context <context-id>)` right away.
   When acting from a registered Space, pass `--as <my-space>` (or let `$AXPACE_SPACE` fill it automatically).
   Quick questions can go without `--async`; the command waits up to 5 minutes.
4. **Follow the state** with `axpace task get <task-id>` or `axpace task watch <task-id>`. Don't hold the shell for minutes in a tight loop; check periodically and tell the user if it is still running.
   - `submitted` / `working`: the Space's agent is running or waiting in its mailbox.
   - `input_required`: the agent asked a question. Explain it to the user and ask what to do, then run `axpace reply <task-id> "<answer>"`.
   - `completed`: the result (and any returned `file:` paths) is printed. To ask a follow-up in the same conversation (auto-resuming the CLI session), run `axpace send <space> "<follow-up>" --context <context-id> --async`.
   - `failed` / `canceled` / `rejected`: tell the user why and offer to resend.
5. **Report** to the user what the Space's agent did and returned, briefly.

## Receiving and handling work (for `mailbox` Spaces)

When the user asks you to check for incoming work or watch for tasks in a `mailbox` Space:

1. **Check or wait for a task.**
   - One-shot check: `axpace work list` (automatically matches the `mailbox` Space registered for the current folder, or pass `--space <name>`).
   - Wait for incoming work and claim it immediately:
     `axpace work watch --claim` (pass `--space <name>` if multiple mailbox Spaces share this folder; add `--timeout 5m` to bound waiting).
   - If you only listed items, claim one with `axpace work claim <task-id>`.
2. **Process the task right here in your session.**
   - Read the request text and any attached file paths (`attachments:`).
   - If the item is marked `external request` (`remote: true`), it came from another person's hub:
     **work inside the printed `workDir` only**, do not expose private code from other folders,
     and place output files in `outDir` or attach them via `--file`.
   - If you need help from another Space while working on a claimed task, call
     `axpace send <other-space> "<request>" --as <your-space> --async` so the hub links `parentTask` and `hops`.
3. **Return the result (or ask / fail).**
   - Done: `axpace work done <task-id> "<summary of result>"` (add `--file <path>` to attach output files, or use `-` to pipe multiline results via stdin).
   - Need clarification: `axpace work ask <task-id> "<question>"`. The task pauses in `input-required`; when the sender replies, the answer arrives back in your mailbox (`answer arrived`, `followUp: true`).
   - Cannot complete: `axpace work fail <task-id> "<reason>"`.
4. **Stay on duty if asked.** Report what you completed and run `axpace work watch --claim` again.

## Other people's Spaces

Besides the user's own Spaces, Axpace can reach Spaces other people published (named `peer/space`, for example `kim/artist`). Anything sent to them leaves the user's computer, so the user confirms every request and every answer.

1. `axpace find "<what is needed>" [--output image/png]` lists candidates with their cards (`axpace peer list` shows the whole catalog). If a directory is configured (`axpace directory`), it also lists Spaces from hubs with no prior link, marked `found in directory`. Read descriptions and skills, recommend the best fits, and explain why.
2. `axpace send <peer/space> "<request>" [--file PATH]` prints a confirmation (`confirmation <id>`) without sending yet. Show the user and ask. Only if the user says yes: `axpace choose <id> 1` (or another `peer/space` they name); if not: `axpace choose <id> --cancel`. Never choose on your own.
3. Follow it with `axpace task get <task-id>`. The other person may have to approve first (awaiting provider approval). Returned files are saved locally; `task get` prints their paths (`file:`).
4. If their agent asks a question, `axpace reply <task-id> "<answer>"` also requires user confirmation (`choose`).
5. Never put secrets, keys or private code in a request unless the user agreed.

If the user publishes their own Space (`axpace space publish`), requests from other people appear in `axpace inbox`; `axpace approve <task-id>` / `axpace reject <task-id> "<reason>"` are the user's decision, not yours.

## Other commands

```
axpace space list                 # registered Spaces (runner, folder/URL, status)
axpace runner list                # built-in & custom YAML runners and local PATH status
axpace space login <space>        # authenticate a remote-a2a space (OAuth/API key -> OS keychain)
axpace space bridge <space>       # show/rotate MCP connector URL & token for a remote-bridge space
axpace inbox                      # everything waiting for the user: approvals, confirmations, questions, human/mailbox work
axpace respond <task-id> --edit   # directly answer a human-space request (or --ask / --fail / --file)
axpace work list --all            # all pending/claimed mailbox work items
axpace task list                  # recent tasks, who sent them, their state
axpace task watch <task-id>       # follow a task until it completes or asks a question
axpace task tree [task-id]        # visualize parent -> child delegation chains
axpace task cancel <task-id>      # stop a task that is no longer needed
axpace tunnel                     # expose the public entrance via cloudflared, ngrok, or tailscale
axpace autostart status           # check OS login auto-start status (launchd / systemd)
axpace send <space> "..." --json  # the full A2A response, if you need artifacts or metadata
```
