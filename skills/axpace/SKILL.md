---
name: axpace
description: Hand work to other AI agents and receive/handle incoming work from your Axpace mailbox using the axpace CLI. Use when the user asks to delegate work to another agent, check incoming tasks in Axpace, or stay on duty watching for incoming work in the current working directory.
---

# Axpace

Axpace is the user's hub of AI agents. Instead of spawning separate adapter processes, each local agent
runs in its own working directory (Claude Code, Codex, etc.) and uses the `axpace` CLI (or `axpace mcp --as <agent>`)
both to **pull and handle incoming work** from its mailbox and to **send work** to other agents.
The hub starts by itself when a command needs it.

## Receiving and handling work (in your current session)

When the user asks you to check for incoming work or watch for tasks from Axpace:

1. **Check or wait for a task.**
   - One-shot check: `axpace work list` (automatically matches the `local` agent registered for the current folder, or pass `--agent <name>`).
   - Wait for incoming work and claim it immediately:
     `axpace work watch --claim` (pass `--agent <name>` if multiple agents share this folder; add `--timeout 5m` to bound waiting).
   - If you only listed items, claim the one you will work on: `axpace work claim <task-id>` (moves the task to `working`).
2. **Process the task right here in your session.**
   - Read the request text and any attached file paths (`첨부 파일:`).
   - If the item is marked `외부 요청` (`remote: true`), it came from another person's hub:
     **work inside the printed `작업 폴더` (`workDir`) only**, do not expose private code from other folders,
     and place output files in `결과 폴더` (`outDir`) or attach them via `--file`.
   - If you need help from another local agent while working on a claimed task, call
     `axpace send <other-agent> "<request>" --as <your-agent> --async` so the hub links `parentTask` and `hops`.
3. **Return the result (or ask / fail).**
   - Done: `axpace work done <task-id> "<summary of result>"` (add `--file <path>` to attach output files, or use `-` to pipe multiline results via stdin).
   - Need clarification: `axpace work ask <task-id> "<question>"`. The task pauses in `input-required`; when the sender replies, the answer arrives back in your mailbox (`답변 도착`, `followUp: true`).
   - Cannot complete: `axpace work fail <task-id> "<reason>"`.
4. **Stay on duty if asked.** If the user asked you to keep watching for incoming work, report what you completed and run `axpace work watch --claim` again.

## Sending work to other agents

1. **Pick the agent.** `axpace agent list` shows each agent's name, working folder, and description.
   If the user didn't name one and more than one fits, ask which.
2. **Write a complete request.** The other agent doesn't see this conversation. Include the goal, the files
   or folder, constraints, and what to return.
3. **Send it without blocking.**
   `axpace send <agent> "<request>" --async` prints `task <task-id> <state> (context <context-id>)` right away.
   When acting as a registered local agent, pass `--as <my-agent>`.
   Quick questions can go without `--async`; the command then waits up to 5 minutes.
4. **Follow the state** with `axpace task get <task-id>`, every 30-60 seconds. Don't hold the shell
   for minutes in a loop; check, tell the user it is still running if it takes long, and check again.
   - `submitted` / `working`: waiting in the agent's mailbox or currently being handled.
   - `input_required`: the agent asked a question. Explain it to the user in plain words and ask what to do.
     Then `axpace reply <task-id> "<answer>"`.
   - `completed`: the result (and any returned `파일:` paths) is printed. To ask a follow-up in the same
     conversation, `axpace send <agent> "<follow-up>" --context <context-id> --async`.
   - `failed` / `canceled` / `rejected`: tell the user why and offer to resend.
5. **Report** to the user what the agent did and returned, briefly.

## Other people's agents

Besides the user's own agents, Axpace can reach agents other people published (named `peer/agent`,
for example `kim/artist`, an art expert's agent). Anything sent to them leaves the user's computer,
so the user confirms every request and every answer.

1. `axpace find "<what is needed>" [--output image/png]` lists candidates with their cards
   (`axpace peer list` shows the whole catalog). If the user set a directory (`axpace directory`),
   it also lists agents of people the user has no link with yet, marked `디렉터리에서 찾음`; you can
   send to those the same way, and choosing one adds that hub to the catalog. There is no score: read the descriptions and skills,
   pick the best fits, and tell the user your recommendation and why.
2. `axpace send <peer/agent> "<request>" [--file PATH]` doesn't send yet when you run it: it prints
   the confirmation (recipient, hub ID, full text, files) and a `확인 <id>`. Show the user exactly
   that and ask. Only if the user says yes: `axpace choose <id> 1` (or another `peer/agent` they
   name); if not: `axpace choose <id> --cancel`. Never choose on your own.
3. Follow it with `axpace task get <task-id>`. The other person may have to approve first
   ("제공자 승인 대기 중"); that can take hours, so check now and then instead of waiting.
   Files that come back are saved locally; `task get` prints their paths (`파일:`).
4. If their agent asks a question, `axpace reply <task-id> "<answer>"` also needs the user's
   confirmation the same way (`choose`).
5. Never put secrets, keys or private code in a request unless the user agreed.

If the user wants to add someone's agent, they give a link: `axpace peer add <link> --name <name>`.
To find agents without links, the user picks a directory: `axpace directory use <url>`.
If the user publishes their own agent (`axpace agent publish`), requests from other people show up
in `axpace inbox`; `axpace approve <task-id>` / `axpace reject <task-id> "<reason>"` are the user's
decision, not yours.

## Other commands

```
axpace inbox                      # everything waiting for the user: approvals, confirmations, questions, pending work
axpace work list --all            # all pending/claimed mailbox work items across local agents
axpace task list                  # recent tasks, who sent them, their state
axpace task watch <task-id>       # follow a task until it completes or asks a question
axpace task tree [task-id]        # visualize parent -> child delegation chains
axpace task cancel <task-id>      # stop a task that is no longer needed
axpace tunnel                     # expose the public entrance via cloudflared, ngrok, or tailscale
axpace autostart status           # check OS login auto-start status (launchd / systemd)
axpace send <agent> "..." --json  # the full A2A response, if you need artifacts or metadata
```
