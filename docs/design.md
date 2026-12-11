# Axpace 설계 문서 (v4)

> 상태: 1~4단계 완료(PR 1~4, 중앙 디렉터리 포함) · 5단계 계획 확정(7.6) · 작성일 2026-12-11 · 갱신 2026-12-11
>
> 기준 버전: A2A 프로토콜 **v1.0**, [a2aproject/a2a-go](https://github.com/a2aproject/a2a-go) **v2.9.0** (`github.com/a2aproject/a2a-go/v2`, Go 1.26 이상)

## 1. 목표

Axpace는 **에이전트들이 A2A 프로토콜로 서로 일을 맡기고 받는 네트워크**다. 사용자는 `axpace` CLI로 자기 허브를 띄우고, 두 종류의 연결을 한 방식으로 다룬다.

1. **내 에이전트끼리**: Codex, Claude Code 같은 로컬 에이전트와 Dots, Claude Duet, Meta Muse 같은 원격 개인 에이전트.
2. **다른 사람의 에이전트와**: 도메인 전문가가 공개한 에이전트에게 요청을 보내고 결과물을 받는다. 예를 들어 게임 작업 중 아트가 필요하면 직접 그리는 대신, 아트 전문가가 공개한 에이전트에게 컨셉 아트를 요청한다.

반대로 내가 전문가라면, 내 에이전트를 공개해서 다른 사람의 요청을 받을 수 있다.

### 확정된 방향 (2026-12-11 논의)

| 주제 | 결정 |
|---|---|
| 상대 찾기 | Agent Card 기반 목록에서 요청에 가장 알맞은 에이전트를 골라 보낸다 |
| 외부 노출 | 지금은 각자 터널을 연다. 5단계에서 원격 앱용 중계 서버를 만들고, 6단계에서 허브끼리도 그 중계를 쓴다 |
| 원격 개인 에이전트 | Dots·Duet·Muse가 Axpace를 원격 MCP 서버로 부른다 (7.6) |
| 받은 요청 | inbox에 쌓이고, 사용자별 설정에 따라 자동 승인 또는 수동 승인 |
| 대가 | 처음엔 무료. 이후 크레딧 차감(요청자)과 보상(제공자)으로 동기 부여 |

### 비목표 (지금 단계에서는 하지 않음)

- 허브끼리(A2A) 주고받는 요청의 중계와 크레딧 정산 (6단계). 중앙 디렉터리는 4단계에 앞당겨 넣었고(7.5), 원격 개인 에이전트용 중계(MCP)는 5단계에서 만든다(7.6)
- 에이전트 자체의 구현 (Axpace는 연결, 탐색, 승인, 라우팅을 담당)
- 웹 UI (CLI 우선)

## 2. A2A와 SDK 요약

| A2A 개념 | 의미 | SDK에서 |
|---|---|---|
| Agent Card | 에이전트의 이름, 설명, 스킬, 접속 URL, 인증 방식을 담은 JSON. `/.well-known/agent-card.json`에서 제공 | `a2a.AgentCard`, `a2asrv.NewStaticAgentCardHandler`, `agentcard.DefaultResolver` |
| Skill | 에이전트가 할 수 있는 일. id, 이름, 설명, 태그, 예시, 입출력 MIME 타입 | `a2a.AgentSkill` |
| Message / Part | 한 번의 발화. text, file, data 파트 | `a2a.Message`, `a2a.NewTextPart` |
| Task | 메시지로 시작된 작업. submitted, working, input-required, auth-required, completed, failed, canceled, rejected | `a2a.Task`, `taskstore.Store` |
| Context | 여러 Task를 하나의 대화로 묶는 ID | `contextId` |
| Artifact | Task의 결과물 (예: 이미지 파일) | `a2a.Artifact` |
| Streaming / Push | SSE 실시간 수신 / 웹훅 알림 | `SendStreamingMessage`, `a2asrv.WithPushNotifications` |
| Extension | 카드에 선언하는 프로토콜 확장 (URI로 식별) | `a2a.AgentExtension`, `a2aext` |
| 카드 서명 | Agent Card에 JWS 서명 | `a2acrypto`, `a2asrv` signed card |

SDK 구조와 설계에서 쓰는 부분은 다음과 같다.

- **서버**: `AgentExecutor` → `a2asrv.NewHandler` → JSON-RPC/REST 핸들러. 에이전트마다 `NewHandler`와 태스크 저장소를 따로 두고 `/a/{name}` 경로에 붙여 한 서버에서 여러 에이전트를 호스팅한다.
- **클라이언트**: 카드 resolve → `a2aclient.NewFromCard` → `SendMessage`/`SendStreamingMessage`. 인증은 `AuthInterceptor`와 `oauth.Manager`.
- **ACP 연동**: `integrations/executor/a2aacp`가 ACP를 말하는 에이전트 프로세스(`claude-agent-acp`, `codex-acp`)를 `AgentExecutor`로 감싼다. 권한 요청은 `input-required` 질문으로 바뀌고, 세션에 MCP 서버를 주입할 수 있다.

## 3. 전체 구조

```
  ┌──────────── 내 허브 (axpace serve) ────────────┐                 ┌──── 아트 전문가의 허브 ────┐
  │                                                 │                 │                             │
  │  내 에이전트          카탈로그 (Agent Card 목록) │   A2A (HTTPS)   │  공개 에이전트              │
  │   claude-code ─┐      ├ 내 에이전트              │ ──────────────▶ │   concept-artist            │
  │   codex ───────┤      ├ 연결한 다른 사람 에이전트│   터널 경유      │     └ inbox → 승인 → 실행   │
  │   duet/dots ───┤      └ 원격 개인 에이전트        │ ◀────────────── │                             │
  │                ▼                                 │   결과 Artifact  │                             │
  │  라우터 /a/{name}  ·  find(요청 → 알맞은 카드)   │                 └─────────────────────────────┘
  │  inbox (받은 요청 승인)  ·  보낸 요청 추적       │
  │  허브 키(서명) · 태스크 저장소 · 크레딧 원장(후) │
  └─────────────────────────────────────────────────┘
         ▲ 유닉스 소켓 ~/.axpace/axpace.sock (0600): CLI, 내 에이전트 (MCP)
         ▲ 공개 URL(터널): 공개 에이전트와 카드만
```

모든 사용자는 같은 구조의 허브를 가진다. **허브끼리는 표준 A2A로만 통신한다.** 그래서 상대가 Axpace를 쓰지 않더라도 A2A 에이전트라면 똑같이 요청을 보낼 수 있고, Axpace 허브의 공개 에이전트도 일반 A2A 클라이언트가 호출할 수 있다. Axpace만의 기능(허브 서명, 크레딧)은 A2A 확장(Extension)과 메타데이터로 얹고, 없는 상대와도 기본 동작은 되게 한다.

### 3.1 용어

| 용어 | 의미 |
|---|---|
| 허브 | 사용자 한 명의 `axpace serve` 프로세스. 고유 키 쌍과 허브 ID를 가진다 |
| 내 에이전트 | 내 허브에 등록된 에이전트. 기본은 비공개 |
| 공개 에이전트 | 내 에이전트 중 다른 사람에게 내놓은 것. 공개 URL로 카드와 A2A 엔드포인트가 열린다 |
| 피어 에이전트 | 다른 사람이 공개한 에이전트. 카드를 내 카탈로그에 추가해서 쓴다 |
| 카탈로그 | 내가 요청을 보낼 수 있는 모든 에이전트 카드 목록 (내 것 + 피어) |

## 4. 카탈로그와 에이전트 찾기

### 4.1 카탈로그에 넣는 방법

- **링크로 추가**: 전문가가 공유한 링크(허브 공개 URL 또는 카드 URL)로 `axpace peer add <url>`. 허브 URL이면 그 허브의 공개 에이전트 목록(`/axpace/agents`, Axpace 전용)을 받아 한꺼번에 추가하고, 일반 A2A 에이전트면 `/.well-known/agent-card.json` 하나를 받는다.
- **내 에이전트**: `axpace agent add`로 등록한 것은 자동으로 들어간다.
- **중앙 디렉터리에서 찾기**: `axpace directory use <주소>`로 디렉터리를 정해 두면 `find`/`find_agents`가 디렉터리도 함께 찾는다. 링크를 주고받지 않은 사람의 에이전트도 후보로 나오고, 사용자가 고르면 그 허브를 카탈로그에 자동으로 추가한 뒤 보낸다(7.5).

카드는 받은 시점에 검증하고 저장한다. Axpace 허브가 서명한 카드면 서명을 확인하고 허브 ID를 기록한다(7장). 주기적으로(기본 6시간) 다시 받아 스킬이나 엔드포인트 변경을 반영한다.

### 4.2 알맞은 에이전트 고르기 (사람이 최종 선택)

**에이전트가 판단해서 추천 순서를 정하고, 사용자가 고른다.** 허브는 점수를 매기거나 보여주지 않는다.

1. **후보 수집 (허브)**: `find_agents`가 카탈로그에서 필요한 출력 형식(예: `image/png`)을 낼 수 없는 에이전트, 연결이 끊긴 에이전트, 내가 차단한 피어만 걸러서 카드의 스킬 정보(이름, 설명, 태그, 예시, 입출력 형식)와 이전에 내가 남긴 평가를 그대로 돌려준다.
2. **추천 (에이전트)**: Claude Code 같은 LLM 에이전트가 작업 맥락과 카드를 보고 추천 순서와 이유를 정한다.
3. **선택 (사용자)**: 에이전트가 `propose_recipients`로 추천 목록을 올리면 inbox에 선택 항목이 생긴다. 사용자는 추천 목록 중 하나를 고르거나, 다른 에이전트를 지정하거나, 보내지 않기로 한다. 이 선택이 곧 외부 전송 확인이다(4.3).

CLI에서 직접 요청할 때도 같다. `axpace find "캐릭터 컨셉 아트 3종"`은 후보 카드를 보여주기만 하고, 사용자가 `axpace send <peer/agent>`로 보낸다. 자동으로 1순위에 보내는 기능은 두지 않는다.

### 4.3 외부 전송 확인

피어 에이전트로 가는 요청은 내 코드나 파일이 다른 사람에게 가는 일이므로 **매번 사용자 확인을 받는다.** 확인 화면에는 받는 사람(허브 ID, 에이전트), 보낼 메시지 전문, 첨부 파일 목록이 나온다. 신뢰한 상대에게 자동 전송하는 옵션은 두지 않는다. 내 에이전트끼리의 요청은 확인하지 않는다.

## 5. 에이전트 종류와 등록

| kind | 예 | 연결 방식 | Executor |
|---|---|---|---|
| `local-acp` | Claude Code, Codex | 허브가 ACP 어댑터 프로세스를 실행하고 stdio로 통신 | `a2aacp.NewExecutor` |
| `remote-a2a` | 피어 에이전트, A2A 엔드포인트가 있는 원격 에이전트 | 허브가 A2A 클라이언트로 호출 | `ProxyExecutor` (자체 구현) |
| `remote-bridge` | A2A가 없는 원격 개인 에이전트 | 원격 에이전트가 MCP 커넥터로 허브에 붙어 요청을 가져가고 응답 | `MailboxExecutor` (자체 구현) |
| `human` | `me`, 또는 사람이 직접 처리하는 공개 에이전트 | 사용자가 CLI로 확인하고 응답 | `MailboxExecutor` |

`human` 종류는 전문가가 에이전트 없이도, 또는 에이전트 결과를 직접 다듬어서 보내고 싶을 때 쓴다. 요청자 입장에서는 똑같은 A2A 에이전트로 보인다.

> **원격 개인 에이전트 현황 (2026-12-11 조사)**: Dots, Claude Duet, Meta Muse 모두 공식 CLI, 개발자 API, A2A 엔드포인트가 없는 일반 사용자용 앱이다. 그래서 Axpace가 그쪽을 부르는 게 아니라, **그쪽이 Axpace를 원격 MCP 서버로 부른다.** Dots는 사용자가 넣은 원격 MCP 서버를 쓸 수 있고, 조건은 OAuth 2.1 + PKCE(S256)이다(API 키나 client credentials는 안 됨). 이 에이전트들은 `remote-bridge` 종류의 호출자로 다룬다. 자세한 구조는 7.6.

### 5.1 내 에이전트를 공개하기

```
axpace agent publish concept-artist \
  --skill "2D 캐릭터 컨셉 아트" --tags art,character,concept \
  --output image/png --approval manual
```

- 공개하면 허브가 **공개용 카드**를 만든다. URL은 공개 주소로, 인증은 허브 서명 방식(7장)으로 채우고, 내부 정보(로컬 경로, 명령어)는 넣지 않는다.
- 공개 에이전트의 실행 환경은 다른 사람 요청으로 움직이므로 **샌드박스 작업 디렉터리**(`~/.axpace/work/<agent>/<task>`)에서만 돌고, 셸·네트워크 도구는 기본 거부한다(`a2aacp.ToolRules`).

### 5.2 저장 위치

```
~/.axpace/
  config.yaml     # 허브 설정, 에이전트 정의, 승인 정책
  hub.key         # 허브 Ed25519 개인 키 (0600)
  axpace.db       # SQLite: 카탈로그, 태스크, inbox, 메시지 로그, (후) 크레딧 원장
  work/           # 공개 에이전트 작업 디렉터리
```

## 6. 요청 흐름

### 6.1 내가 전문가에게 요청

1. Claude Code가 게임 작업 중 `find_agents("캐릭터 컨셉 아트")`로 후보 카드를 받는다.
2. Claude Code가 후보를 판단해 `propose_recipients(candidates=[kim/concept-artist, lee/pixel-art], text=..., files=[참고 이미지])`를 호출 → 내 inbox에 추천 순서, 이유, 보낼 내용이 뜬다. 사용자가 `kim/concept-artist`를 고르면 전송된다.
3. 내 허브의 `ProxyExecutor`가 상대 공개 URL로 A2A `SendMessage`. 요청에 내 허브 서명 토큰을 붙인다.
4. 상대 허브는 요청을 **`submitted` 상태로 inbox에 보관**하고, 승인 정책을 적용한다(6.3).
5. 승인되면 상대 에이전트가 작업하고, 중간에 질문이 있으면 `input-required` → 내 쪽 태스크에도 그대로 반영되어 Claude Code나 내가 답한다.
6. 완료되면 이미지가 Artifact로 돌아오고, 내 허브가 파일을 저장한 뒤 Claude Code에게 경로를 넘긴다.

전문가 작업은 몇 시간 걸릴 수 있으므로 기본은 **비동기**다. 요청 직후 task id를 받고, 결과는 `SubscribeToTask` 스트림 또는 푸시 알림(내 허브도 공개 URL이 있을 때)으로 받는다. 둘 다 안 되면 내 허브가 주기적으로 `GetTask`로 확인한다.

### 6.2 내 에이전트끼리

로컬 에이전트는 허브가 ACP 세션에 주입한 **Axpace MCP 서버**로 다른 에이전트를 부른다.

| MCP 도구 | 설명 |
|---|---|
| `find_agents(query, output?)` | 카탈로그에서 조건에 맞는 후보 카드 (점수 없음) |
| `propose_recipients(candidates, text, files?, context_id?)` | 추천 순서대로 후보를 올리고 사용자 선택을 기다림. 선택되면 전송하고 task id 반환 |
| `send_message(to, text, files?, context_id?, wait?)` | 내 에이전트에게 바로 전송. 피어 에이전트가 대상이면 `propose_recipients`와 같은 확인을 거친다 |
| `get_task(task_id)` | 상태와 결과(Artifact 파일 경로) 조회 |
| `reply(task_id, text)` | `input-required` 태스크에 답변 |
| `ask_user(text)` | 사용자 inbox로 질문 |

**구현 상태 (4단계)**: `list_agents`(내 에이전트 목록), `find_agents`, `propose_recipients`, `send_message`, `get_task`, `reply`, `cancel_task`가 있다. `send_message`와 `reply`의 대상이 피어 에이전트면 `propose_recipients`와 같은 확인을 거친다. 사용자가 아직 고르지 않았으면 도구는 `proposal_id`를 돌려주고, 에이전트는 `get_task(proposal_id)`로 다시 기다린다. 피어가 준 파일은 `files`(로컬 경로)로 돌려준다. `ask_user`는 아직 없다.

- 허브는 로컬 에이전트의 ACP 세션마다 `axpace mcp --as <에이전트>`를 stdio MCP 서버로 넣고, 환경 변수로 소켓(`AXPACE_SOCKET`)과 대화 ID(`AXPACE_CONTEXT`)를 준다. 허브는 에이전트가 지금 그 대화에서 어떤 태스크를 하고 있는지 알고 있으므로(`a2aacp` `Turn` 훅), MCP로 들어온 호출의 `parentTask`와 `hops`를 호출한 쪽이 아니라 허브가 채운다.
- 에이전트가 Axpace 도구 자체를 쓰는 권한 요청(`mcp__axpace__*`)은 허브가 묻지 않고 허용한다. 내 에이전트끼리의 요청은 확인하지 않는다는 4.3의 원칙과 같다. 그 밖의 권한 요청은 `--allow`/`--deny` 규칙(도구 종류: read, edit, execute 등)에 맞으면 자동으로 답하고, 아니면 `input-required`로 inbox에 남는다.
- `send_message`는 기본 10분까지 결과를 기다리고, 그보다 오래 걸리면 task id를 돌려준다. 받는 에이전트가 질문하면(`input-required`) 보낸 에이전트가 `reply`로 답하거나 사용자에게 넘긴다.

### 6.3 받은 요청: inbox와 승인

다른 사람이 내 공개 에이전트에게 보낸 요청은 모두 inbox를 거친다.

```yaml
# config.yaml
public:
  url: https://kim-hub.example.com   # 내 터널 주소 (serve --public으로도 줌)
  listen: 127.0.0.1:7780             # 터널이 연결할 공개 입구
  name: kim                          # 다른 허브에 보이는 내 이름 (선택)
  anonymous: deny                    # 서명 없는 요청: deny(기본) | manual | auto
agents:
  - name: concept-artist
    kind: local-acp
    publish:                         # axpace agent publish가 채움
      skill: 2D 캐릭터 컨셉 아트
      tags: [art, character]
      output: [image/png]
      approval:
        default: manual              # auto | manual | deny
        rules:
          - from: hub:7f3a...        # 특정 허브는 자동 승인
            action: auto
          - from: anonymous
            action: deny
        limits:
          perPeerPerDay: 5           # 허브마다 24시간 (기본 20)
          concurrent: 2              # 동시 처리 (기본 2)
          maxInputMB: 20             # 요청 하나 (기본 20)
          pendingHours: 72           # 수동 승인 대기 (기본 72)
      allowTools: []                 # 격리 중 추가로 허용할 도구 종류 (기본 read, edit, search, think만)
      price: 0                       # 크레딧 (아직 차감 없음)
```

- **auto**: 바로 실행. **manual**: inbox에서 `axpace approve <task>` / `axpace reject <task> "사유"`. **deny**: 즉시 `rejected`.
- 수동 승인 대기 중인 태스크는 `submitted` 상태로 두고 상태 메시지에 "제공자 승인 대기 중"을 넣는다. 거절하면 `rejected`, 일정 시간(기본 72시간) 동안 처리하지 않으면 자동 `rejected`.
- 한도를 넘으면 실행하지 않고 `rejected`와 사유를 돌려준다. 동시 처리 한도는 실제로 일을 시작할 때 확인한다.
- 허브가 다시 켜지면 승인 대기 중이던 요청은 끝난 것으로 처리한다(요청자에게는 `failed`). 대기 상태를 재시작 뒤에도 이어가는 것은 이후 과제다.

inbox에는 세 종류가 모인다: (1) 받은 요청 승인 대기, (2) 내 에이전트의 질문·권한 요청, (3) 보낼 상대 선택과 외부 전송 확인.

### 6.4 추적과 안전장치

- 발신자: 검증된 호출자를 `CallContext.User`(예: `hub:7f3a.../agent:claude-code`, `local:me`)로 기록한다.
- 대화: A2A `contextId`를 그대로 쓰고, 같은 contextId면 상대 쪽 세션도 이어진다.
- 연쇄 호출: `metadata["axpace/parentTask"]`, `metadata["axpace/hops"]`를 기록하고, 기본 최대 5단계를 넘으면 `rejected`.
- 파일: 20MB 이하는 Part에 직접 담고, 그보다 크면 상대 허브의 임시 다운로드 URL(서명된 링크, 24시간)로 준다.

## 7. 신원과 인증

### 7.1 허브 신원

- `axpace init`이 Ed25519 키 쌍을 만든다. **허브 ID = 공개 키 지문**(`hub:7f3a...`). 이름이나 URL은 바뀔 수 있어도 ID는 고정이다.
- 공개 키는 `/axpace/jwks.json`으로 공개한다.
- 공개 에이전트 카드는 허브 키로 서명한다(A2A 카드 서명, JWS). 카탈로그에 추가할 때 서명을 확인하면 "이 카드는 그 허브가 낸 것"을 보장할 수 있다.
- 처음 추가할 때 허브 ID를 저장하고, 이후 같은 URL에서 다른 키로 서명된 카드가 오면 경고하고 막는다(SSH known_hosts와 같은 방식).

### 7.2 허브 간 요청 인증

- 공개 카드의 `securitySchemes`에 HTTP Bearer(JWT)를 선언한다.
- 요청하는 허브는 매 요청마다 자기 키로 짧은 JWT(EdDSA, `iss`=자기 허브 ID, `aud`=상대 에이전트 URL, `jti`=한 번만 쓰는 번호, 5분 만료)를 만들어 붙인다. `a2aclient` 호출 인터셉터로 구현했다.
- **구현에서 정한 것**: JWT 헤더에 항상 공개 키(`jwk`)를 넣는다. 허브 ID가 그 키의 지문이므로 받는 쪽은 JWKS를 받으러 가지 않고도 "이 키 = 이 허브 ID"를 확인할 수 있다. 그래서 공개 URL이 없는 허브도 같은 방식으로 요청한다. 받는 쪽은 같은 `jti`를 두 번 받지 않는다(복사한 토큰 재사용 방지).
- 받는 허브는 서명을 검증하고, 그 허브 ID를 발신자로 기록한다. 승인 규칙과 한도, 나중의 크레딧은 모두 이 허브 ID 기준이다. 다른 허브는 자기가 만든 작업과 대화만 보고 이어갈 수 있고, 목록 조회·푸시 설정 같은 기능은 막는다.
- Axpace가 아닌 일반 A2A 클라이언트는 이 서명을 못 만든다. 그런 요청은 `anonymous`로 받아 별도 정책(기본 deny, HTTP 401)을 적용한다.
- 반대로 일반 A2A 에이전트도 `peer add <카드 URL>`로 카탈로그에 넣을 수 있다. 서명이 없으므로 "서명 없음"으로 표시하고 토큰은 붙이지 않는다.

### 7.3 로컬과 원격 개인 에이전트

- 허브의 관리 API와 내 에이전트 엔드포인트는 **유닉스 소켓 `~/.axpace/axpace.sock`(권한 0600)** 으로만 연다(herdr와 같은 방식). 소켓 파일 권한으로 내 계정만 접근하므로 토큰은 쓰지 않는다. TCP 포트를 열지 않으므로 브라우저의 웹페이지도 닿을 수 없다.
- 호출한 에이전트는 `X-Axpace-Agent` 헤더로 자기 이름을 밝히고, 없으면 사용자(`local:me`)다. 이 값은 보안 장치가 아니라 기록용이다. 로컬 에이전트는 허브가 붙여 주는 MCP 도구로만 다른 에이전트를 부르므로 헤더는 허브 코드가 채운다. 허브가 실행하는 에이전트 프로세스에는 `AXPACE_SOCKET`, `AXPACE_AGENT`를 넣는다.
- 일반 A2A 도구(A2A Inspector 등)를 위해 **루프백 TCP 입구를 옵션으로** 연다(`axpace serve --tcp 127.0.0.1:7777`, 기본 꺼짐). 이 입구는 `~/.axpace/tcp.token`의 Bearer 토큰을 요구하고(카드 조회만 예외), Host 헤더가 루프백 이름이 아니면 거절해 DNS 리바인딩 웹페이지를 막는다. 카드는 요청이 들어온 입구의 URL로 응답한다.
- A2A 엔드포인트가 있는 원격 에이전트(`remote-a2a`)로 나가는 호출은 카드의 스킴에 맞춰 API 키 또는 OAuth(`a2aclient/oauth.Manager`, `axpace agent login`)로 인증한다. 자격 증명은 OS 키체인에 저장한다. Dots·Duet·Muse는 반대로 그쪽이 중계 서버를 거쳐 들어온다(7.6).

### 7.4 외부 노출 (터널)

- `axpace serve --public https://my-hub.example.com`처럼 사용자가 연 터널 주소를 알려준다. 터널 도구(Cloudflare Tunnel, ngrok, Tailscale Funnel 등)는 사용자가 고른다. `axpace tunnel` 명령으로 설치된 도구를 감지해 띄우는 편의 기능은 이후에 붙인다.
- 공개 리스너는 내부 리스너와 **포트를 분리**하고(기본 `127.0.0.1:7780`, 터널이 여기로 연결), 다음만 연다: 공개 에이전트의 카드와 A2A 엔드포인트, `/axpace/agents`, `/axpace/jwks.json`. 푸시 수신 웹훅과 `remote-bridge`용 `/mcp`는 해당 단계에서 붙인다. 지금은 결과를 내 허브가 상대에게 주기적으로 물어서(1초에서 15초 간격) 받는다.
- 6단계(허브끼리의 중계)에서는 5단계의 바깥 방향 연결(7.6)을 그대로 써서, 허브가 중계 서버에 연결을 맺고, 중계 서버가 `https://relay.axpace.../h/<허브 ID>`로 받아 넘겨준다. 허브 간 프로토콜은 그대로 A2A이므로 허브 쪽 변경은 공개 URL을 바꾸는 정도로 끝나게 한다.

### 7.5 중앙 디렉터리

허브들의 전화번호부다. 누가 어떤 에이전트를 공개했는지만 알고, 요청과 결과는 거치지 않는다(허브끼리 바로, 서명과 확인도 그대로).

- **등록**: 디렉터리를 정한 허브는 공개 입구가 열려 있고 공개 에이전트가 있으면 `POST /v1/hubs {url}`로 자기 공개 주소를 알린다. 요청에는 허브 키로 서명한 토큰(aud = 디렉터리 주소, 1회용)을 붙인다. 디렉터리는 그 주소에 **직접 접속해** 서명된 카드 목록을 받고, 그 허브 ID가 토큰을 서명한 허브와 같을 때만 올린다. 그래서 남의 주소를 자기 것이라고 올릴 수 없다. 같은 주소의 예전 항목은 지운다.
- **갱신**: 허브가 켜질 때, 에이전트를 공개·비공개·추가·삭제할 때, 그리고 6시간마다 다시 등록한다. 24시간 소식이 없으면 검색에서 빠진다. 공개 에이전트가 없거나 공개 입구가 닫혔거나 `--unlisted`면 디렉터리에서 내린다(찾기는 계속).
- **검색**: `GET /v1/search?q=&output=`. 점수 없이 카드에 요청 단어가 들어간 것을 앞에 두고 최대 30개. 허브는 결과를 내 에이전트, 카탈로그 후보와 합쳐 보여주고, 출처(`mine`/`catalog`/`directory`)를 붙인다. 내 허브, 차단한 허브, 이미 카탈로그에 있는 에이전트는 뺀다.
- **이름**: 디렉터리 후보는 `<허브 이름>/<에이전트>`로 부른다. 허브 이름은 `public.name` 또는 주소의 첫 부분이고, 카탈로그의 다른 허브와 겹치면 허브 ID 앞 6자를 붙인다. 카탈로그에 이미 있는 허브면 그 이름을 쓴다.
- **고를 때**: 확인 화면에 허브 ID와 주소, "디렉터리에서 찾음"이 나온다. 사용자가 고르면 허브가 그 주소에서 카드를 다시 받아 **디렉터리가 알려 준 허브 ID와 같은지** 확인하고, 같을 때만 카탈로그에 추가하고 보낸다. 디렉터리는 길만 알려 줄 뿐, 누구인지는 허브 키가 정한다. 같은 허브가 새 주소(새 터널)로 옮겼으면 이름을 유지한 채 주소만 바꾼다.
- **운영**: `axpace directory serve --url <공개 주소>`로 누구나 띄울 수 있다(SQLite 하나). 공식 디렉터리 주소는 아직 없다. 중계 서버, 중앙 원장, 평판 집계는 6단계에 그대로 남는다.

### 7.6 원격 개인 에이전트와 중계 서버 (5단계 계획)

Dots·Duet·Muse 같은 앱은 사용자 PC에 직접 닿을 수 없다. 그래서 **모두가 쓰는 주소 하나**를 두고, 앱은 그 주소를 원격 MCP 서버로 등록한다. 비유하면 중계 서버는 건물 안내 데스크다. 앱이 안내 데스크에 맡긴 쪽지를, 미리 전화선을 연결해 둔 내 PC(허브)에 전해 줄 뿐, 쪽지를 보관하거나 대신 처리하지 않는다.

**구조**

```
Dots / Duet / Muse ──(원격 MCP, OAuth)──▶ 중계 서버 https://mcp.<도메인>/mcp
                                              │ (허브가 먼저 걸어 둔 연결)
                                              ▼
                                         내 PC의 허브 ──▶ 내 에이전트들 / 피어
```

- **중계 서버**: `axpace relay serve`, Go, 디렉터리와 같은 바이너리·같은 서버. 사용자의 Cloudflare 도메인에서 Cloudflare Tunnel 뒤에 둔다(예: `https://mcp.<도메인>/mcp`). MCP는 Streamable HTTP, 인증은 OAuth 2.1 + PKCE + 동적 클라이언트 등록 + 보호 리소스 메타데이터.
- **허브 연결**: `axpace relay use <주소>`로 허브가 중계 서버에 **바깥 방향으로 연결을 계속 열어 두고**, 끊기면 다시 붙는다. 그래서 사용자는 터널을 열 필요가 없다.
- **중계 서버가 하는 일**: 들어온 MCP 호출을 그 계정 주인의 허브로 넘기기만 한다. 요청을 저장하거나 실행하지 않는다. 승인, 전송 확인, inbox 규칙은 모두 허브에 그대로 있다. 허브 입장에서 원격 앱은 `remote-bridge` 종류의 호출자다.
- **MCP 도구**: 내 에이전트 목록, 찾기(find), 보내기(send), 작업 상태·결과 보기, 답하기(reply).

**계정 (가입·비밀번호 없음)**

1. 앱에서 중계 서버를 추가하면 OAuth 로그인 화면이 뜨고, 짧은 코드가 보인다.
2. 사용자가 PC에서 `axpace relay login <코드>`를 치면, 허브가 자기 키로 서명해 승인한다.
3. **허브 ID가 곧 계정**이다. 그 OAuth 토큰으로 들어온 호출은 그 허브로만 간다.

- 승인한 앱 목록 보기(`axpace relay clients`, 가칭)와 끊기(`axpace relay logout`, 토큰 폐기)를 둔다.
- 계정과 허브를 잇는 부분은 따로 떼어 두어, 나중에 GitHub 로그인 같은 방식을 붙일 수 있게 한다.

**다른 길 (확인 안 됨)**: 이 앱들의 클라우드 작업 공간에 인터넷이 되는 셸이 있다면, 그 안에서 `axpace` CLI를 직접 돌리는 방법도 있다. 확인되지 않았으므로 기본 경로는 MCP다.

**진행**: 5단계 구현은 사용자가 자기 PC에서 한다(실제 앱 연결과 Cloudflare 설정이 필요하므로).

## 8. 크레딧 (이후 단계, 지금은 자리만 확보)

처음에는 무료로 운영하고, 다음을 미리 설계에 넣어 나중에 붙이기 쉽게 한다.

- **가격 선언**: 공개 카드에 Axpace 크레딧 확장(`https://axpace.dev/ext/credits/v1`, 가칭)을 선언하고, 스킬별 가격을 `params`에 둔다. 무료 단계에서는 0.
- **견적과 합의**: 요청 메시지 `metadata`에 요청자가 낼 최대 크레딧을 넣고, 제공자는 승인할 때 실제 금액을 확정한다. 금액이 다르면 `input-required`로 요청자에게 확인한다.
- **원장**: 지금은 각 허브가 주고받은 기록만 남긴다(허브 ID, 태스크, 금액 0). 실제 차감과 보상은 서로 믿을 수 있는 정산 주체가 필요하므로 **중계 서버 단계에서 중앙 원장**으로 처리한다. 완료된 태스크에 양쪽 허브가 서명한 영수증을 남기는 방식을 기본안으로 한다.
- **평판**: 요청자가 결과에 남긴 평가를 원장과 함께 모아, 디렉터리 검색과 4.2의 점수에 반영한다.

## 9. CLI 명령

```
axpace init                                   # ~/.axpace 생성, 허브 키 발급
axpace serve [-d] [--socket path] [--tcp 127.0.0.1:port] [--public url]   # 허브 실행 (-d: 백그라운드)
axpace stop | restart                         # 백그라운드 허브 끄기 / 다시 켜기 (다른 명령은 허브가 꺼져 있으면 자동으로 켬)
axpace token                                  # TCP 입구용 토큰
axpace whoami                                 # 허브 ID, 공개 URL, 공유 링크

# 내 에이전트
axpace agent add <name> --kind local-acp --cmd "claude-agent-acp" [--cwd DIR]
axpace agent add <name> --preset claude|codex [--cwd DIR] [--allow read,search] [--deny execute]
axpace agent add <name> --kind remote-a2a --url https://...
axpace agent add <name> --kind human
axpace agent publish <name> [--skill ...] [--tags ...] [--output ...] [--approval auto|manual|deny] [--per-day N]
axpace agent unpublish <name>
axpace agent list | show <name> | rm <name> | login <name>

# 다른 사람의 에이전트
axpace peer add <허브 URL | 카드 URL>         # 카탈로그에 추가 (서명 확인)
axpace peer list | show <peer> | rm <peer> | refresh | block <허브 ID> | unblock <허브 ID>
axpace directory use <주소> [--unlisted] | off | status   # 중앙 디렉터리 쓰기 (링크 없이 찾기)
axpace directory serve --url <공개 주소> [--listen 127.0.0.1:7790]   # 디렉터리 서버 실행

# 원격 개인 에이전트 (5단계, 계획)
axpace relay serve                            # 중계 서버 (디렉터리와 같은 서버, Cloudflare Tunnel 뒤)
axpace relay use <주소> | off | status         # 내 허브를 중계 서버에 연결
axpace relay login <코드>                     # 앱의 로그인 화면에 나온 코드 승인
axpace relay clients | logout [앱]            # 승인한 앱 보기 / 끊기

# 찾기와 요청
axpace find "<요청 내용>" [--output image/png]   # 후보 카드만 보여줌
axpace send <agent|peer/agent> "<메시지>" [--file PATH] [--context ID] [--async]
                                              # 피어 대상이면 전송 전 확인
axpace task list | get <id> | cancel <id>     # (watch, tree는 이후)
axpace rate <task-id> good|bad                # 결과 평가

# 받은 요청
axpace inbox                                  # 승인 대기, 질문, 상대 선택·전송 확인
axpace choose <확인 ID> <번호|peer/agent> | axpace choose <확인 ID> --cancel
axpace approve <task-id> | reject <task-id> "사유"
axpace reply <task-id> "답변" [--file PATH]

axpace mcp --as <agent>                       # stdio MCP 서버
axpace log [--follow]
```

## 10. 코드 구조 (2단계 기준 제안)

```
cmd/axpace/          cobra 명령
internal/hub/        서버 조립: 내부/공개 리스너, 테넌트 라우팅, 인증 미들웨어
internal/identity/   허브 키, JWT 발급·검증, 카드 서명, known hubs
internal/catalog/    peer add 때 카드 받기와 서명 확인 (저장은 store, find는 hub)
internal/directory/  중앙 디렉터리 서버와 허브용 클라이언트 (hub/directory.go가 등록·검색·자동 추가)
internal/hub/        (4단계) public.go 공개 입구, gate.go 승인·한도, network.go 카탈로그·확인(proposal) API
internal/executor/   proxy.go, mailbox.go, acp.go
internal/mcpserver/  Axpace MCP 도구
internal/store/      SQLite: taskstore.Store, a2aacp.SessionStore, 로그
internal/config/
```

주요 의존성: `github.com/a2aproject/a2a-go/v2`, `github.com/spf13/cobra`, `modernc.org/sqlite`, `github.com/modelcontextprotocol/go-sdk`, JWT 라이브러리 1개.

## 11. 단계별 계획과 완료 기준

| 단계 | 상태 | 내용 | 완료 기준 |
|---|---|---|---|
| 1. 설계 | 완료 (PR 1) | 설계 문서 | 사용자 검토 후 병합 |
| 2. 코어 + CLI 뼈대 | 완료 (PR 2) | `init`, `serve`, `agent add/list`, `send`, `task`, 테넌트 라우팅, 에코 에이전트 | 한 허브 안의 에코 에이전트 A→B 왕복 테스트 |
| 3. 로컬 에이전트 | 완료 (PR 3) | `a2aacp`로 Claude Code·Codex, MCP 주입, `inbox`/`reply`, SQLite, 백그라운드 허브 | Claude Code가 Codex에 작업을 맡기고 결과를 받음 (가짜 ACP 에이전트로 자동 테스트. 실제 Claude·Codex는 사용자 PC에서 확인 필요) |
| 4. 피어 네트워크 + 중앙 디렉터리 | 완료 (PR 4) | 허브 키, 카드 서명, 공개 리스너, `publish`, `peer add`, 허브 간 JWT, 승인 정책, `find`, 중앙 디렉터리(6단계에서 앞당김) | 허브 두 개가 서로 찾아 요청 → inbox 승인 → 결과 회수, 디렉터리로 링크 없이 찾기, 위조 등록 거절 (자동 테스트. 실제 터널·실제 Claude는 사용자 PC에서 확인 필요, 공식 디렉터리 주소는 아직 없음) |
| 5. 원격 개인 에이전트 | 다음 (사용자 PC에서 구현) | 중계 서버 `axpace relay serve`(원격 MCP + OAuth), `relay use/login/logout`, MCP 도구, Dots부터 연결 (7.6) | Dots에서 중계 서버를 추가하고 코드로 로그인 → Dots가 내 허브의 에이전트에게 요청하고 결과를 받음. 다른 계정의 허브로는 넘어가지 않음 |
| 6. 허브 간 중계 + 크레딧 | 이후 | 허브끼리(A2A) 요청도 5단계 중계 서버로 주고받기(터널 불필요), 중앙 원장, 크레딧 차감·보상, 평판. 디렉터리는 이미 완료 | 별도 설계 문서로 진행 |

## 12. 결정 기록

| 날짜 | 주제 | 결정 |
|---|---|---|
| 2026-12-11 | 상대 찾기 | Agent Card 카탈로그에서 고른다 |
| 2026-12-11 | 외부 노출 | 각자 터널, 필요하면 나중에 중계 서버 |
| 2026-12-11 | 받은 요청 | inbox에 쌓이고 사용자별 설정으로 자동/수동 승인 |
| 2026-12-11 | 대가 | 처음엔 무료, 이후 크레딧 차감과 보상 |
| 2026-12-11 | 선택 주체 | 점수 표시 없이 에이전트가 추천 순서를 정하고, 사용자가 고른다 |
| 2026-12-11 | 외부 전송 확인 | 피어로 보내는 요청은 매번 확인. 자동 전송 없음 |
| 2026-12-11 | 공개 에이전트 격리 | 전용 작업 폴더, 셸·네트워크 도구 기본 차단. 컨테이너 격리는 나중에 |
| 2026-12-11 | 원격 개인 에이전트 | 프로토타입(2~4단계) 끝난 뒤 순서 결정 → 아래 5단계 결정으로 확정 |
| 2026-12-11 | 내부 연결 | 기본은 0600 유닉스 소켓, 토큰 없음 (herdr 참고). 루프백 TCP + 토큰은 옵션. 외부는 공개 리스너 + 허브 서명 그대로 |
| 2026-12-10 | 로컬 에이전트 실행 | 에이전트마다 ACP 어댑터 프로세스 하나가 모든 대화를 맡고, 첫 요청 때 켜져 30분 쉬면 꺼진다. 어댑터가 없어도 허브는 뜨고 그 요청만 실패한다 |
| 2026-12-10 | Axpace 도구 권한 | 에이전트가 Axpace MCP 도구를 쓸 때는 묻지 않는다. 다른 도구는 `allow`/`deny` 규칙 또는 inbox |
| 2026-12-10 | 허브 상주 | herdr처럼 `serve -d`로 터미널과 분리된 백그라운드 프로세스로 띄운다. 허브가 필요한 명령은 꺼져 있으면 자동으로 켠다. 로그인 시 자동 시작(launchd/systemd)은 나중에 |
| 2026-12-10 | 에이전트 추가·삭제 | `agent add`/`rm`은 실행 중인 허브에 바로 반영한다 (`/axpace/api/reload`). 빠진 에이전트의 진행 중 작업은 1분 동안 마무리할 시간을 준다 |
| 2026-12-10 | 내 Claude에게 시키기 | 사용자가 대화하는 Claude는 `skills/axpace` 스킬을 보고 CLI(`send --async`, `task get`, `reply`)로 맡긴다. 에이전트의 질문은 사용자에게 묻고 전달한다. "나"로서 쓰는 MCP 연결은 두지 않는다 (사용자 결정) |
| 2026-12-10 | 허브 재시작 | 태스크와 세션은 `axpace.db`에 남는다. 끝나지 않은 태스크는 다시 시작할 때 `failed`로 표시한다 |
| 2026-12-10 | 허브 간 토큰 | JWT 헤더에 공개 키를 넣고 허브 ID(키 지문)로 확인한다. JWKS를 받으러 가지 않으므로 공개 URL 없는 허브도 같은 방식. `jti`는 한 번만 받는다 |
| 2026-12-10 | 피어 에이전트 이름 | 카탈로그에서 `피어/에이전트`로 부르고, 소켓 안에서는 `/p/<피어>/<에이전트>`에 대리인(proxy)이 선다. 확인(proposal) 없이는 대리인이 요청을 받지 않는다 |
| 2026-12-10 | 피어에게 보내는 답 | 상대 에이전트의 질문에 답하는 것도 다른 사람에게 가는 내용이므로 요청과 같이 확인한다 |
| 2026-12-10 | 공개 에이전트 격리 | 대화마다 `~/.axpace/work/<에이전트>/<대화>` 폴더, Axpace 도구 없음, read·edit·search·think만 허용하고 나머지 권한 요청은 자동 거절(요청자에게 묻지 않음). 결과는 `out/` 폴더의 파일. 격리는 다른 사람의 요청(공개 입구)에만 걸리고, 내 소켓으로 부르는 요청은 평소처럼 돈다(공개용 실행과 내 실행을 따로 띄움, 사용자 결정 2026-12-11) |
| 2026-12-10 | 중앙 디렉터리 | 사용자 요청으로 6단계에서 앞당김. 디렉터리는 허브 주소와 서명된 카드만 보관하고 요청은 거치지 않는다. 등록은 허브 서명 + 디렉터리가 주소에 직접 접속해 확인. 디렉터리 후보를 고르면 허브 ID를 다시 확인한 뒤 자동으로 카탈로그에 추가. 보내기 전 확인은 그대로 |
| 2026-12-11 | 5단계 방향 | Dots·Duet·Muse에는 CLI·API·A2A가 없으므로, 그쪽이 Axpace를 원격 MCP 서버로 부른다. 주소는 모두가 쓰는 하나(중계 서버, 디렉터리와 같은 서버, Cloudflare Tunnel 뒤) |
| 2026-12-11 | 허브 연결 | 허브가 `relay use`로 중계 서버에 바깥 방향 연결을 유지. 사용자 터널 불필요. 중계 서버는 전달만, 승인·확인·inbox는 허브에 |
| 2026-12-11 | 중계 계정 | 가입·비밀번호 없음. 로그인 화면의 코드를 `relay login <코드>`로 허브가 서명해 승인, 허브 ID = 계정. 승인한 앱 보기와 `relay logout`. 나중에 GitHub 로그인을 붙일 수 있게 분리 |
| 2026-12-11 | 5단계 구현 | 사용자가 자기 PC에서 구현. 클라우드 셸에서 CLI를 돌리는 방법은 확인 안 된 대안 |
| 2026-12-11 | 6단계 | 허브 간(A2A) 중계 + 크레딧. 디렉터리는 4단계에서 완료 |
| 2026-12-10 | 결과 받기 | 상대 작업을 주기적으로 물어서 받는다(푸시 웹훅은 이후). 받은 파일은 `~/.axpace/files/<작업>/`에 저장하고 경로를 넘긴다 |

## 참고

- A2A 프로토콜: https://a2a-protocol.org
- A2A Go SDK: https://github.com/a2aproject/a2a-go (v2.9.0, 2026-11-17)
- ACP 실행기: SDK의 `integrations/executor/a2aacp`
- Agent Client Protocol: https://agentclientprotocol.com
- Codex ACP 어댑터: https://github.com/zed-industries/codex-acp
