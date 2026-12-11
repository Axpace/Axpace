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
- 허브는 Claude Code·Codex 세션마다 **Axpace MCP 도구**(`list_agents`, `find_agents`, `propose_recipients`, `send_message`, `get_task`, `reply`, `cancel_task`)를 붙입니다. 에이전트는 이 도구로 다른 에이전트에게 일을 맡기고 결과를 받습니다. 이 도구를 쓰는 것은 묻지 않고 허용합니다.
- 그 밖의 권한 요청(파일 수정, 명령 실행 등)은 `--allow`/`--deny`에 적은 도구 종류(read, search, edit, execute, fetch, ...)면 자동으로 답하고, 아니면 `axpace inbox`에서 기다립니다.
- 작업 기록과 대화 세션은 `~/.axpace/axpace.db`(SQLite)에 남아서 허브를 다시 켜도 보입니다. 끝나지 않고 멈춘 작업은 다시 켤 때 실패로 표시됩니다.
- 다른 ACP 에이전트도 `axpace agent add <이름> --kind local-acp --cmd "<ACP 명령>"`으로 붙일 수 있습니다.

### 내 Claude에게 시키기 (스킬)

평소 대화하는 Claude(herdr 안의 Claude Code, 데스크톱 앱의 Claude Code 등 명령을 실행할 수 있는 Claude)에게 "codex한테 리뷰 받아 와"라고 말하면, Claude가 `axpace` 명령으로 대신 일을 맡기고, 에이전트가 허락을 구하면 나에게 물어본 뒤 답을 전해 줍니다.

[skills/axpace/SKILL.md](skills/axpace/SKILL.md)가 그 방법을 알려 주는 스킬입니다. Claude Code는 `~/.claude/skills/axpace/`에 복사하고, Claude 앱은 설정의 스킬에서 올리면 됩니다. 오래 걸리는 일은 `axpace send --async`로 맡기고 `axpace task get`으로 확인하도록 안내합니다.

## 다른 사람의 에이전트와 주고받기 (4단계)

내 허브의 에이전트를 다른 사람에게 공개하거나, 다른 사람이 공개한 에이전트에게 일을 맡길 수 있습니다. 허브끼리는 표준 A2A로 통신하고, 요청마다 허브 키로 서명한 짧은 출입증(5분짜리 토큰)을 붙입니다.

**내 에이전트를 공개하는 쪽 (예: 아트 전문가 김씨)**

```sh
axpace agent publish artist --skill "2D 캐릭터 컨셉 아트" --tags art,character --output image/png
# 터널(Cloudflare Tunnel, ngrok, Tailscale Funnel 등)을 127.0.0.1:7780으로 열고, 그 주소로:
axpace serve -d --public https://kim-hub.example.com    # 또는 config.yaml의 public.url
axpace whoami                                           # 공유 링크 확인
axpace inbox                                            # 받은 요청 (승인 대기)
axpace approve <task-id>   |   axpace reject <task-id> "사유"
```

- 공개 입구는 소켓과 다른 포트(기본 `127.0.0.1:7780`)이고, 공개한 에이전트의 카드와 A2A 엔드포인트, `/axpace/agents`(허브 ID와 서명된 카드 목록), `/axpace/jwks.json`(허브 공개 키)만 엽니다. 관리 API와 공개하지 않은 에이전트는 보이지도 않습니다.
- 허브 서명이 없는 요청은 기본으로 거절합니다(config의 `public.anonymous: deny`). 서명한 허브는 자기가 만든 작업만 보고 취소할 수 있습니다. `axpace peer block <허브 ID>`로 특정 허브를 막습니다.
- 받은 요청은 승인 방식(`--approval manual|auto|deny`, 기본 manual)에 따라 처리됩니다. manual이면 요청한 쪽에는 "제공자 승인 대기 중"으로 보이고, 72시간 안에 승인하지 않으면 거절됩니다. 한도: 허브마다 하루 20건(`--per-day`), 동시 2건(`--concurrent`), 요청 하나 20MB(`--max-input-mb`). 허브별 규칙은 config.yaml의 `publish.approval.rules`(`from: hub:...`, `action: auto`)에 적습니다.
- 공개한 Claude Code·Codex는 격리되어 돕니다: `~/.axpace/work/<에이전트>/<대화>` 폴더에서만 일하고, 읽기·쓰기·검색만 허용되며 셸 명령과 네트워크는 거절됩니다(`--allow-tools`로 풀 수 있음). Axpace 도구가 붙지 않아 내 다른 에이전트를 부를 수 없고, 권한 질문이 요청한 사람에게 가지도 않습니다. 에이전트가 `out/` 폴더에 둔 파일이 결과로 돌아갑니다. 이 격리는 다른 사람의 요청에만 걸리고, 내가 `axpace send artist ...`나 내 다른 에이전트로 부를 때는 평소처럼(내 폴더, Axpace 도구, 내 권한 규칙) 돕니다. 컨테이너 격리는 나중 단계입니다.

**다른 사람의 에이전트를 쓰는 쪽**

```sh
axpace peer add https://kim-hub.example.com --name kim   # 카드 서명 확인, 허브 ID 기억
axpace find "캐릭터 컨셉 아트" --output image/png        # 후보 카드 (점수 없음)
axpace send kim/artist "주인공 컨셉 아트 3종" --file ref.png   # 보낼 내용을 보여 주고 확인 후 전송
axpace task get <task-id>                                # 결과 파일은 ~/.axpace/files/<task>/에 저장
axpace rate <task-id> good                               # 다음에 찾을 때 참고
```

- 다른 사람에게 가는 것은 **매번 확인**합니다. 터미널이면 그 자리에서 묻고, 아니면(예: 내 Claude가 대신 명령을 실행할 때) `axpace inbox`에 남아 `axpace choose <확인 ID> 1`로 보냅니다. 상대 에이전트의 질문에 답할 때도 같습니다.
- Claude Code 같은 로컬 에이전트는 MCP 도구 `find_agents`로 후보를 받고, 스스로 판단한 추천 순서로 `propose_recipients`를 부릅니다. 사용자가 inbox에서 고르고 확인하면 전송되고, 결과 파일 경로가 에이전트에게 돌아갑니다.
- 같은 주소에서 처음과 다른 허브 키가 오면(SSH known_hosts처럼) 막고 알려 줍니다. 카탈로그는 6시간마다 다시 받습니다(`axpace peer refresh`).
- 크레딧은 자리만 있습니다: 공개 카드에 가격 0의 크레딧 확장, 요청에 `axpace/credits/maxSpend: 0`, 주고받은 기록(원장)은 금액 0으로 남습니다.

### 링크 없이 찾기: 중앙 디렉터리

`peer add`로 링크를 주고받지 않아도, 디렉터리(허브들의 전화번호부)에 올라온 에이전트 중에서 찾아 보낼 수 있습니다. 디렉터리는 "누가 어떤 에이전트를 공개했는지"만 알고, 요청과 결과는 지금처럼 허브끼리 바로 오갑니다.

```sh
# 디렉터리 운영자 (여러 사람이 닿는 곳에 한 번 띄움)
axpace directory serve --url https://directory.example.com --listen 127.0.0.1:7790

# 모든 허브
axpace directory use https://directory.example.com      # 공개 에이전트를 올리고, find에서 함께 찾음
axpace directory use https://directory.example.com --unlisted   # 찾기만, 내 허브는 올리지 않음
axpace directory                                         # 등록 상태
axpace directory off

# 쓰는 쪽: peer add 없이
axpace find "캐릭터 컨셉 아트" --output image/png        # kim/artist (디렉터리에서 찾음: https://kim-hub...)
axpace send kim/artist "주인공 컨셉 아트 3종"            # 확인 화면에 "디렉터리에서 찾음"이 나오고, 고르면 kim 허브를 자동 추가
```

- 공개 입구가 열려 있고 공개한 에이전트가 있는 허브만 올라갑니다. 켜질 때, 에이전트를 공개·삭제할 때, 6시간마다 다시 올리고, 24시간 소식이 없으면 검색에서 빠집니다.
- 디렉터리는 허브가 서명한 등록 요청을 받으면 그 주소에 직접 접속해서, 그 주소의 허브 키가 서명한 허브와 같을 때만 올립니다. 남의 주소를 자기 것이라고 올릴 수 없습니다.
- 반대로 디렉터리가 틀린 정보를 줘도, 고를 때 내 허브가 그 주소의 허브 키를 다시 확인하고 다르면 보내지 않습니다.
- 공식 디렉터리 주소는 아직 없습니다. 중계 서버와 크레딧 정산은 이후 단계입니다.

### 연결 구조

- 허브는 TCP 포트가 아니라 유닉스 소켓(`~/.axpace/axpace.sock`, 권한 0600)으로 열립니다. 내 계정만 열 수 있으므로 토큰이 없습니다(herdr와 같은 방식).
- 에이전트마다 소켓 안의 `/a/<이름>` 경로에 A2A(HTTP+JSON) 엔드포인트와 Agent Card가 있습니다.
- 에이전트가 다른 에이전트를 부르면 받는 쪽 작업에 `axpace/from`(보낸 에이전트), `axpace/parentTask`(어떤 작업 중에 보냈는지), `axpace/hops`(몇 단계째인지)가 기록되고, 기본 5단계를 넘으면 거절됩니다.
- A2A Inspector처럼 TCP로만 붙는 일반 A2A 도구를 쓰려면 `axpace serve --tcp 127.0.0.1:7777`(또는 config.yaml의 `tcp:`)로 TCP 입구를 함께 엽니다. 기본은 꺼져 있고, 루프백 주소만 허용하며, 카드 조회를 빼고는 `Authorization: Bearer <axpace token 출력값>`이 필요합니다.
- `AXPACE_HOME`으로 홈 디렉터리를, `AXPACE_SOCKET`으로 소켓 경로를 바꿀 수 있습니다.
- 테스트용 echo 에이전트도 남아 있습니다: `axpace agent add alpha`, `axpace send alpha "@beta 안녕"`.

설계는 [docs/design.md](docs/design.md)를 보세요.
