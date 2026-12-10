# Axpace

사용자의 에이전트(Codex, Claude Code 같은 로컬 에이전트와 원격 에이전트)가 [A2A 프로토콜](https://a2a-protocol.org)로 서로 요청을 주고받는 공간을 만드는 Go CLI 서비스입니다.

공식 [A2A Go SDK](https://github.com/a2aproject/a2a-go)를 사용합니다.

## 빠르게 써보기 (3단계: Claude Code·Codex 연결)

Go 1.26 이상이 필요합니다. Claude Code와 Codex는 ACP 어댑터로 붙습니다.

```sh
npm i -g @agentclientprotocol/claude-agent-acp   # Claude Code 어댑터
npm i -g @zed-industries/codex-acp               # Codex 어댑터 (또는 brew install codex-acp)
go install ./cmd/axpace

axpace init                                       # ~/.axpace 생성 (허브 키, config.yaml)
cd ~/work/my-game
axpace agent add claude --preset claude --allow read,search   # 이 폴더에서 일하는 Claude Code
axpace agent add codex --preset codex                         # 같은 폴더의 Codex
axpace serve -d                                   # 허브를 백그라운드로 실행 (터미널을 닫아도 계속)

axpace send claude "codex에게 테스트 실행을 맡기고 결과를 요약해줘"
axpace inbox                                      # 에이전트가 권한을 묻거나 질문한 작업
axpace reply <task-id> once                       # 이번만 허용 (always, reject도 가능)
axpace task list                                  # 누가 누구에게 보냈는지 (local:me, agent:claude)
axpace task get <task-id>
```

- 허브는 herdr처럼 백그라운드에서 계속 돕니다. `axpace serve -d`로 띄우고, 꺼져 있을 때 `send`, `inbox`, `reply`, `task`를 쓰면 알아서 켭니다. `axpace stop`으로 끄고 `axpace restart`로 다시 켭니다. `agent add`/`agent rm`은 실행 중인 허브에 바로 반영됩니다(재시작 필요 없음, config.yaml을 손으로 고쳤을 때만 `restart`). 허브 로그는 `~/.axpace/logs/hub.log`. 컴퓨터를 재부팅하면 다시 켜야 합니다(다음 명령을 쓰면 자동으로 켜짐).
- 어댑터가 설치되어 있지 않으면 `--preset`이 `npx` 명령으로 대신 등록합니다. 어댑터는 첫 요청 때 켜지고 30분 동안 일이 없으면 꺼집니다. 어댑터의 로그는 `~/.axpace/logs/<이름>.log`에 남습니다.
- 허브는 Claude Code·Codex 세션마다 **Axpace MCP 도구**(`list_agents`, `send_message`, `get_task`, `reply`, `cancel_task`)를 붙입니다. 에이전트는 이 도구로 다른 에이전트에게 일을 맡기고 결과를 받습니다. 이 도구를 쓰는 것은 묻지 않고 허용합니다.
- 그 밖의 권한 요청(파일 수정, 명령 실행 등)은 `--allow`/`--deny`에 적은 도구 종류(read, search, edit, execute, fetch, ...)면 자동으로 답하고, 아니면 `axpace inbox`에서 기다립니다.
- 작업 기록과 대화 세션은 `~/.axpace/axpace.db`(SQLite)에 남아서 허브를 다시 켜도 보입니다. 끝나지 않고 멈춘 작업은 다시 켤 때 실패로 표시됩니다.
- 다른 ACP 에이전트도 `axpace agent add <이름> --kind local-acp --cmd "<ACP 명령>"`으로 붙일 수 있습니다.

### 내 Claude 앱에서 쓰기 (MCP, 스킬)

평소 대화하는 Claude(데스크톱 앱, herdr 안의 Claude Code 등)에게 "codex한테 리뷰 받아 와"라고 말하면 Claude가 대신 Axpace 에이전트에게 일을 맡기고, 에이전트가 허락을 구하면 나에게 물어본 뒤 답을 전해 줍니다.

```sh
claude mcp add axpace -- axpace mcp      # Claude Code에 Axpace 도구 추가
```

Claude Desktop은 `claude_desktop_config.json`의 `mcpServers`에 `"axpace": {"command": "axpace", "args": ["mcp"]}`를 넣습니다(`axpace`가 PATH에 없으면 전체 경로). `--as` 없이 실행한 `axpace mcp`는 "나"로서 호출하고, 허브가 꺼져 있으면 켭니다.

[skills/axpace/SKILL.md](skills/axpace/SKILL.md)는 언제 누구에게 맡기고 질문을 어떻게 전할지 알려 주는 스킬입니다. Claude Code는 `~/.claude/skills/axpace/`에 복사하고, Claude 앱은 설정의 스킬에서 올리면 됩니다. MCP 도구가 없는 곳에서는 스킬이 CLI(`axpace send --async`, `task get`, `reply`)를 쓰도록 안내합니다.

### 연결 구조

- 허브는 TCP 포트가 아니라 유닉스 소켓(`~/.axpace/axpace.sock`, 권한 0600)으로 열립니다. 내 계정만 열 수 있으므로 토큰이 없습니다(herdr와 같은 방식).
- 에이전트마다 소켓 안의 `/a/<이름>` 경로에 A2A(HTTP+JSON) 엔드포인트와 Agent Card가 있습니다.
- 에이전트가 다른 에이전트를 부르면 받는 쪽 작업에 `axpace/from`(보낸 에이전트), `axpace/parentTask`(어떤 작업 중에 보냈는지), `axpace/hops`(몇 단계째인지)가 기록되고, 기본 5단계를 넘으면 거절됩니다.
- A2A Inspector처럼 TCP로만 붙는 일반 A2A 도구를 쓰려면 `axpace serve --tcp 127.0.0.1:7777`(또는 config.yaml의 `tcp:`)로 TCP 입구를 함께 엽니다. 기본은 꺼져 있고, 루프백 주소만 허용하며, 카드 조회를 빼고는 `Authorization: Bearer <axpace token 출력값>`이 필요합니다.
- `AXPACE_HOME`으로 홈 디렉터리를, `AXPACE_SOCKET`으로 소켓 경로를 바꿀 수 있습니다.
- 테스트용 echo 에이전트도 남아 있습니다: `axpace agent add alpha`, `axpace send alpha "@beta 안녕"`.

설계는 [docs/design.md](docs/design.md)를 보세요.
