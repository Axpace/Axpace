---
name: axpace
description: Hand work to the user's other AI agents (Claude Code, Codex and others registered in Axpace) with the axpace CLI and bring back their results. Use when the user asks to have another agent do, review or check something, or names one of their Axpace agents.
---

# Axpace

Axpace is the user's hub of AI agents. Each agent is a coding agent (Claude Code, Codex, ...) assigned
to a folder; it works in the background and returns a result. You act for the user through the
`axpace` CLI in the shell: you send the request, follow it, and pass the agent's questions to the user.
The hub starts by itself when a command needs it.

## Flow

1. **Pick the agent.** `axpace agent list` shows each agent's name, what it does and whether it runs.
   If the user didn't name one and more than one fits, ask which.
2. **Write a complete request.** The agent doesn't see this conversation. Include the goal, the files
   or folder, constraints, and what to return.
3. **Send it without blocking.**
   `axpace send <agent> "<request>" --async` prints `task <task-id> <state> (context <context-id>)` right away.
   Quick questions can go without `--async`; the command then waits up to 5 minutes.
4. **Follow the state** with `axpace task get <task-id>`, every 30-60 seconds. Don't hold the shell
   for minutes in a loop; check, tell the user it is still running if it takes long, and check again.
   - `working` / `submitted`: still running.
   - `input_required`: the agent asks a question or needs permission (for example to run a command).
     The output shows the question. Explain it to the user in plain words and ask what to do.
     Don't approve on your own. Then `axpace reply <task-id> "<answer>"`; for permissions answer
     `once`, `always` or `reject`.
   - `completed`: the result is printed. To ask a follow-up in the same session (the agent remembers
     what it did), `axpace send <agent> "<follow-up>" --context <context-id> --async`.
   - `failed` / `canceled` / `rejected`: tell the user why (the printed message) and offer to resend.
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
axpace inbox                      # everything waiting for the user: approvals, confirmations, questions
axpace task list                  # recent tasks, who sent them, their state
axpace task cancel <task-id>      # stop a task that is no longer needed
axpace send <agent> "..." --json  # the full A2A response, if you need artifacts or metadata
```
