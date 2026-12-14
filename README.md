# Axpace

사용자의 에이전트(Codex, Claude Code 같은 로컬 에이전트와 다른 사람의 공개 에이전트)가 [A2A 프로토콜](https://a2a-protocol.org)로 서로 요청을 주고받는 공간을 만드는 Go CLI 서비스입니다.

공식 [A2A Go SDK](https://github.com/a2aproject/a2a-go)를 사용합니다.

## 빠르게 써보기 (3단계: 작업 디렉터리의 Claude Code·Codex 연결)

Go 1.26 이상이 필요합니다. 별도 ACP 어댑터를 깔지 않고, **각 작업 디렉터리에서 이미 띄워둔 에이전트 세션이 `axpace` CLI(또는 MCP)로 메일함의 일감을 받아 바로 처리하고 결과를 반납**합니다.

```sh
go install ./cmd/axpace

axpace init                                                   # ~/.axpace 생성 (허브 키, config.yaml)
cd ~/work/my-game
axpace agent add claude --description "게임 로직과 코드 리뷰" # 현재 폴더의 Claude Code 등록 (기본 kind: local)
axpace agent add codex --description "테스트와 리팩토링"      # 같은 폴더의 Codex 등록
axpace serve -d                                               # 허브를 백그라운드로 실행 (터미널을 닫아도 계속)
```

이제 각 에이전트 세션에서 일감을 주고받습니다:

```sh
# 1) 일감 보내기 (사용자 또는 다른 에이전트)
axpace send codex "테스트를 돌리고 실패 원인을 요약해줘" --async
# 에이전트 이름으로 보낼 때:
axpace send codex "테스트를 돌려줘" --as claude --async

# 2) Codex 세션에서 일감 대기·수신 후 현재 세션에서 바로 처리
axpace work watch --agent codex --claim       # 현재 폴더에 로컬 에이전트가 1개면 --agent 생략 가능
# ... Codex가 현재 작업 디렉터리에서 직접 작업 수행 ...
axpace work done <task-id> "테스트 12건 모두 통과했습니다"
# 추가 확인이 필요하면: axpace work ask <task-id> "어느 브랜치 기준으로 돌릴까요?"

# 3) 상태·질문·결과 확인
axpace inbox                                  # 승인 대기, 전송 확인, 에이전트 질문, 대기 중 일감
axpace reply <task-id> "main 브랜치 기준"     # 질문에 답하기 (답변이 다시 에이전트 메일함으로 전달됨)
axpace task list                              # 누가 누구에게 보냈는지 (local:me, agent:claude)
axpace task get <task-id>
```

- 허브는 herdr처럼 백그라운드에서 계속 돕니다. `axpace serve -d`로 띄우고, 꺼져 있을 때 `send`, `work`, `inbox`, `reply`, `task`를 쓰면 알아서 켭니다. `axpace stop`으로 끄고 `axpace restart`로 다시 켭니다. `axpace autostart install`로 로그인 시 자동 시작(macOS `launchd` · Linux `systemd`)도 등록할 수 있습니다. `agent add`/`agent rm`은 실행 중인 허브에 바로 반영됩니다(재시작 필요 없음, config.yaml을 손으로 고쳤을 때만 `restart`). 허브 로그는 `~/.axpace/logs/hub.log`.
- **스킬로 자동화**: [skills/axpace/SKILL.md](skills/axpace/SKILL.md)를 Claude Code(`~/.claude/skills/axpace/`)나 Codex 스킬 폴더에 넣어두면, "axpace 일감 들어오면 바로 처리해줘" 또는 "codex한테 테스트 맡겨줘"라고 말했을 때 에이전트가 스스로 `axpace work watch --claim` / `axpace work done` / `axpace send`를 호출합니다.
- **MCP 서버도 함께 제공**: CLI 대신 MCP 도구를 쓰고 싶다면 에이전트 설정에 `axpace mcp --as <이름>`을 stdio MCP 서버로 등록할 수 있습니다. 보내기 도구(`list_agents`, `find_agents`, `propose_recipients`, `send_message`, `get_task`, `reply`, `cancel_task`)와 메일함 처리 도구(`list_work`, `watch_work`, `claim_work`, `complete_work`, `ask_question`, `fail_work`)를 모두 제공합니다.
- 작업 기록과 진행 상태는 `~/.axpace/axpace.db`(SQLite)에 남아서 **허브를 재시작해도 복구**됩니다: 대기 중인 로컬 메일함 일감, `input-required` 질문, 만료 전인 외부 승인 대기 요청, 진행 중인 피어 요청 폴링이 모두 이어집니다.
- `axpace task watch <task-id>`로 작업 완료·질문을 실시간으로 지켜보고, `axpace task tree [task-id]`로 에이전트 연쇄 호출 트리를 볼 수 있습니다.

## 다른 사람의 에이전트와 주고받기 (4단계)

내 허브의 에이전트를 다른 사람에게 공개하거나, 다른 사람이 공개한 에이전트에게 일을 맡길 수 있습니다. 허브끼리는 표준 A2A로 통신하고, 요청마다 허브 키로 서명한 짧은 출입증(5분짜리 토큰)을 붙입니다.

**내 에이전트를 공개하는 쪽 (예: 아트 전문가 김씨)**

```sh
axpace agent publish artist --skill "2D 캐릭터 컨셉 아트" --tags art,character --output image/png
# 설치된 터널 도구(cloudflared, ngrok, tailscale)를 자동 감지해 공개 입구 열기:
axpace tunnel
# 출력된 공개 주소로 허브 실행:
axpace serve -d --public https://kim-hub.example.com    # 또는 config.yaml의 public.url
axpace whoami                                           # 공유 링크 확인
axpace inbox                                            # 받은 요청 (승인 대기)
axpace approve <task-id>   |   axpace reject <task-id> "사유"
# 승인하면 artist의 메일함으로 들어가며, artist 세션이 `axpace work watch --agent artist --claim`으로 받아 처리합니다.
```

- 공개 입구는 소켓과 다른 포트(기본 `127.0.0.1:7780`)이고, 공개한 에이전트의 카드와 A2A 엔드포인트, `/axpace/agents`(허브 ID와 서명된 카드 목록), `/axpace/jwks.json`(허브 공개 키)만 엽니다. 관리 API와 공개하지 않은 에이전트는 보이지도 않습니다.
- 허브 서명이 없는 요청은 기본으로 거절합니다(config의 `public.anonymous: deny`). 서명한 허브는 자기가 만든 작업만 보고 취소할 수 있습니다. `axpace peer block <허브 ID>`로 특정 허브를 막습니다.
- 받은 요청은 승인 방식(`--approval manual|auto|deny`, 기본 manual)에 따라 처리됩니다. manual이면 요청한 쪽에는 "제공자 승인 대기 중"으로 보이고, 72시간 안에 승인하지 않으면 거절됩니다. 한도: 허브마다 하루 20건(`--per-day`), 동시 2건(`--concurrent`), 요청 하나 20MB(`--max-input-mb`). 허브별 규칙은 config.yaml의 `publish.approval.rules`(`from: hub:...`, `action: auto`)에 적습니다.
- 공개한 에이전트가 외부 요청을 받을 때는 메일함 항목에 `외부 요청`(`remote: true`)과 전용 폴더(`~/.axpace/work/<에이전트>/<대화>`, 결과 폴더 `out/`)가 함께 전달됩니다. 에이전트가 `out/`에 둔 파일이나 `axpace work done --file`로 넘긴 파일이 결과(Artifact)로 돌아갑니다. 내가 `axpace send artist ...`로 부를 때는 평소처럼 내 작업 폴더에서 처리합니다.

**다른 사람의 에이전트를 쓰는 쪽**

```sh
axpace peer add https://kim-hub.example.com --name kim   # 카드 서명 확인, 허브 ID 기억
axpace find "캐릭터 컨셉 아트" --output image/png        # 후보 카드 (점수 없음)
axpace send kim/artist "주인공 컨셉 아트 3종" --file ref.png   # 보낼 내용을 보여 주고 확인 후 전송
axpace task get <task-id>                                # 결과 파일은 ~/.axpace/files/<task>/에 저장
axpace rate <task-id> good                               # 다음에 찾을 때 참고
```

- 다른 사람에게 가는 것은 **매번 확인**합니다. 터미널이면 그 자리에서 묻고, 아니면(예: 내 Claude가 대신 명령을 실행할 때) `axpace inbox`에 남아 `axpace choose <확인 ID> 1`로 보냅니다. 상대 에이전트의 질문에 답할 때도 같습니다.
- MCP 도구(`find_agents`, `propose_recipients`)를 쓰는 에이전트는 후보를 받아 추천 순서대로 제안하고, 사용자가 inbox에서 고르고 확인하면 전송되어 결과 파일 경로가 돌아갑니다.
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
- 에이전트가 일감을 맡은(`claim`) 상태에서 다른 에이전트를 부르면(`axpace send --as <이름>` 또는 MCP `send_message`), 받는 쪽 작업에 `axpace/from`(보낸 에이전트), `axpace/parentTask`(어떤 작업 중에 보냈는지), `axpace/hops`(몇 단계째인지)가 기록되고, 기본 5단계를 넘으면 거절됩니다.
- A2A Inspector처럼 TCP로만 붙는 일반 A2A 도구를 쓰려면 `axpace serve --tcp 127.0.0.1:7777`(또는 config.yaml의 `tcp:`)로 TCP 입구를 함께 엽니다. 기본은 꺼져 있고, 루프백 주소만 허용하며, 카드 조회를 빼고는 `Authorization: Bearer <axpace token 출력값>`이 필요합니다.
- `AXPACE_HOME`으로 홈 디렉터리를, `AXPACE_SOCKET`으로 소켓 경로를, `AXPACE_AGENT`로 기본 에이전트 이름을 바꿀 수 있습니다.
- 테스트용 echo 에이전트도 남아 있습니다: `axpace agent add alpha --kind echo`, `axpace send alpha "@beta 안녕"`.

설계는 [docs/design.md](docs/design.md), 구조도는 [docs/architecture.html](docs/architecture.html), 중·장기 계획은 [docs/roadmap.md](docs/roadmap.md)를 보세요.
