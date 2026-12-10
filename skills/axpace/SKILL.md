---
name: axpace
description: Hand work to the user's other AI agents (Claude Code, Codex and others registered in Axpace) and bring back their results. Use when the user asks to have another agent do, review or check something, or names one of their Axpace agents.
---

# Axpace

Axpace is the user's hub of AI agents. Each agent is a coding agent (Claude Code, Codex, ...) assigned
to a folder; it works in the background and returns a result. You act for the user: you send the
request, follow it, and pass the agent's questions to the user.

## Which interface

- If you have the `axpace` MCP tools (`list_agents`, `send_message`, `get_task`, `reply`, `cancel_task`), use them.
- Otherwise use the `axpace` CLI in the shell. The hub starts by itself when needed.

## Flow

1. **Pick the agent.** `list_agents` (or `axpace agent list`) shows each agent's name and what it does.
   If the user didn't name one and more than one fits, ask which.
2. **Write a complete request.** The agent doesn't see this conversation. Include the goal, the files
   or folder, constraints, and what to return.
3. **Send it.**
   - MCP: `send_message(to, text)`. It waits up to 50 seconds.
   - CLI: `axpace send <agent> "<request>" --async` prints the task ID right away. Then poll with
     `axpace task get <task-id>` every 30-60 seconds; don't block the shell for minutes.
4. **Follow the state.**
   - `working` / `submitted`: still running. Check again (`get_task` with `wait_seconds: 50`, or `axpace task get`).
   - `input-required`: the agent asks a question or needs permission (for example to run a command).
     Show the question to the user in plain words and ask what to do. Don't approve on your own.
     Pass the answer with `reply(task_id, text)` or `axpace reply <task-id> "<answer>"`.
     For permissions answer `once`, `always` or `reject`.
   - `completed`: use the result. To ask a follow-up in the same session (the agent remembers what
     it did), send again with `context_id` (MCP) or `--context <context-id>` (CLI).
   - `failed` / `canceled` / `rejected`: tell the user why (the status message) and offer to resend.
5. **Report** to the user what the agent did and returned, briefly.

## Useful commands

```
axpace agent list                 # agents and whether the hub is running
axpace inbox                      # every task waiting for the user's answer
axpace task list                  # recent tasks
axpace task cancel <task-id>      # stop a task that is no longer needed
```
