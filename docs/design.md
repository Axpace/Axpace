# Axpace 설계 문서 (초안)

> 상태: 초안 · 작성일 2026-12-10 · 대상: 1단계(설계 확정)
>
> 기준 버전: A2A 프로토콜 **v1.0**, [a2aproject/a2a-go](https://github.com/a2aproject/a2a-go) **v2.9.0** (`github.com/a2aproject/a2a-go/v2`, Go 1.26 이상)

## 1. 목표

Axpace는 한 사용자가 가진 여러 에이전트가 **A2A 프로토콜로 서로 요청을 주고받는 공간**이다. 사용자는 `axpace` CLI 하나로 허브를 띄우고, 에이전트를 등록하고, 메시지를 보내고, 받은 요청을 확인한다.

- **로컬 에이전트**: Codex, Claude Code 등 사용자 컴퓨터에서 실행되는 코딩 에이전트
- **원격 에이전트**: Dots(OpenAI), Claude Duet(Anthropic), Meta Muse 등 클라우드에서 실행되는 개인 에이전트
- **사용자 자신**: 에이전트가 사용자에게 묻거나 승인을 요청할 수 있도록, 사용자도 허브 안의 한 참여자(`me`)로 취급한다.

### 비목표 (지금 단계에서는 하지 않음)

- 여러 사용자가 공유하는 멀티테넌트 SaaS
- 에이전트 자체의 구현 (Axpace는 연결과 라우팅만 담당)
- 웹 UI (CLI 우선, 필요하면 나중에)

## 2. A2A와 SDK 요약

설계에 직접 쓰이는 개념만 정리한다.

| A2A 개념 | 의미 | SDK에서 |
|---|---|---|
| Agent Card | 에이전트의 이름, 설명, 스킬, 접속 URL(`supportedInterfaces`), 인증 방식(`securitySchemes`)을 담은 JSON. `/.well-known/agent-card.json`에서 제공 | `a2a.AgentCard`, `a2asrv.NewStaticAgentCardHandler`, `agentcard.DefaultResolver` |
| Message | 한 번의 발화. `role`(user/agent)과 `parts`(text, file, data)로 구성 | `a2a.Message`, `a2a.NewTextPart` |
| Task | 메시지로 시작된 작업 단위. 상태: submitted, working, input-required, auth-required, completed, failed, canceled, rejected | `a2a.Task`, `taskstore.Store` |
| Context | 여러 Task를 하나의 대화로 묶는 ID | `contextId` |
| Artifact | Task의 결과물 | `a2a.Artifact` |
| Streaming | SSE로 상태/결과를 실시간 수신 | `Client.SendStreamingMessage`, `SubscribeToTask` |
| Push Notification | 긴 작업이 끝나면 웹훅으로 알림 | `a2asrv.WithPushNotifications`, `push.NewHTTPPushSender` |
| Transport | JSON-RPC, HTTP+JSON(REST), gRPC | `a2asrv.NewJSONRPCHandler`, `NewRESTHandler`, `a2agrpc` |

SDK의 핵심 구조는 다음과 같다.

- **서버**: `AgentExecutor`(에이전트 로직, `Execute`가 `a2a.Event` 스트림을 반환) → `a2asrv.NewHandler`(태스크 저장, 큐, 푸시 처리) → 트랜스포트 핸들러(JSON-RPC/REST/gRPC).
- **클라이언트**: Agent Card를 resolve → `a2aclient.NewFromCard`로 트랜스포트에 맞는 클라이언트 생성 → `SendMessage`/`SendStreamingMessage`.
- **테넌트**: `a2asrv.NewTenantRESTHandler("/{*}", ...)`로 URL 경로에서 테넌트 ID를 꺼내 `ExecutorContext.Tenant`에 넣어준다. 하나의 서버에서 여러 에이전트를 호스팅할 때 쓸 수 있다.
- **인증**: 서버는 미들웨어가 `CallContext.User`를 채우는 방식, 클라이언트는 `AuthInterceptor` + `CredentialsService`, OAuth 2.0은 `a2aclient/oauth.Manager`가 처리한다.
- **ACP 연동 (중요)**: `integrations/executor/a2aacp`는 [Agent Client Protocol](https://agentclientprotocol.com)을 말하는 에이전트 프로세스를 `AgentExecutor`로 감싼다. Context ↔ ACP 세션, Task ↔ `session/prompt`로 매핑되고, 권한 요청은 `input-required` 상태의 질문(Structured Input 확장)으로 바뀐다. 세션마다 MCP 서버를 주입할 수 있다(`SessionParams.MCPServers`). Claude Code는 `claude-agent-acp`, Codex는 `codex-acp`(Zed) 어댑터로 ACP를 지원하므로 **로컬 에이전트 어댑터를 거의 직접 만들 필요가 없다.**

## 3. 전체 구조

```
                       ┌───────────────────────── axpace serve (허브, 127.0.0.1:7420) ─────────────────────────┐
  axpace CLI ──A2A──▶  │  라우터  /a/{agent}/...   (JSON-RPC + REST, 테넌트 = 에이전트 이름)                     │
  (send/inbox/reply)   │     │                                                                                    │
                       │     ├─ claude-code ─▶ ACP Executor (a2aacp) ──stdio──▶ claude-agent-acp 프로세스        │
  로컬 에이전트가       │     ├─ codex       ─▶ ACP Executor (a2aacp) ──stdio──▶ codex-acp 프로세스               │
  다른 에이전트 호출 ──MCP──▶ axpace MCP 서버 (send_message, list_agents, get_task ...)                         │
                       │     ├─ duet/dots/muse ─▶ Proxy Executor ──A2A client──▶ 원격 A2A 엔드포인트             │
                       │     └─ me          ─▶ Inbox Executor (사용자에게 온 요청을 보관, 사용자가 reply)         │
                       │                                                                                          │
                       │  레지스트리(Agent Card) · 태스크 저장소 · 감사 로그   (~/.axpace, SQLite)               │
                       └──────────────────────────────────────────────────────────────────────────────────────────┘
```

허브는 **모든 에이전트 앞에 서는 A2A 게이트웨이**다. 각 등록 에이전트는 허브 안에서 `/a/{name}` 경로를 가진 하나의 A2A 에이전트로 노출된다. 어떤 에이전트에게 보내든 요청 형식은 동일한 A2A이고, 허브가 에이전트 종류에 맞는 Executor로 넘긴다.

허브를 거치게 하는 이유는 다음과 같다.

1. **로컬 에이전트는 스스로 A2A 서버가 아니다.** 허브가 프로세스를 띄우고 A2A로 감싸야 한다.
2. **누가 누구에게 무엇을 보냈는지**를 한 곳에서 기록하고 `inbox`로 보여줄 수 있다.
3. 원격 에이전트의 **자격 증명을 허브 한 곳에서만** 관리할 수 있다. 로컬 에이전트는 원격 토큰을 보지 못한다.

## 4. 에이전트 종류와 등록

### 4.1 종류

| kind | 예 | 연결 방식 | Executor |
|---|---|---|---|
| `local-acp` | Claude Code, Codex | 허브가 ACP 어댑터 프로세스를 실행하고 stdio로 통신 | `a2aacp.NewExecutor` |
| `remote-a2a` | A2A 엔드포인트가 있는 원격 에이전트 | 허브가 A2A 클라이언트로 호출 | `ProxyExecutor` (자체 구현) |
| `remote-bridge` | A2A를 제공하지 않는 원격 에이전트 | 원격 에이전트가 MCP 커넥터로 허브에 접속해서 요청을 꺼내가고 응답 | `MailboxExecutor` (자체 구현) |
| `user` | `me` | 사용자가 CLI로 확인/응답 | `MailboxExecutor` |

> **원격 에이전트 현황 (2026-12 조사 기준)**: Dots, Claude Duet, Meta Muse 모두 공개된 A2A 엔드포인트나 개발자 API를 찾지 못했다. 세 제품 모두 커넥터(앱 연동)는 지원한다. 그래서 1차 설계는 이렇게 간다.
> - 원격 에이전트가 A2A 엔드포인트를 제공하면 → `remote-a2a`로 바로 연결
> - 제공하지 않으면 → Axpace 허브를 **원격 MCP 커넥터로 노출**해서 원격 에이전트가 허브에 붙는 `remote-bridge` 방식. 이 경우 허브를 인터넷에 노출해야 하므로 OAuth와 터널이 필요하다(6장).
>
> 각 제품이 실제로 커스텀 MCP 커넥터를 붙일 수 있는지는 4단계에서 제품별로 확인한다.

### 4.2 등록 = Agent Card 확보

모든 에이전트는 등록 시점에 Agent Card를 가진다.

- `remote-a2a`: `agentcard.DefaultResolver.Resolve(ctx, baseURL)`로 원격 카드를 받아 저장한다. 카드에 서명(`signatures`)이 있으면 `a2acrypto`로 검증한다. 주기적으로(기본 1시간) 다시 받아 변경을 감지한다.
- `local-acp`: 허브가 설정에서 카드를 생성한다. 이름, 설명, 스킬(예: `code.edit`, `code.review`, `shell.run`), `capabilities.streaming=true`, Structured Input 확장 선언.
- 허브는 원본 카드와 별도로 **허브용 카드**를 만들어 `/a/{name}/.well-known/agent-card.json`에 제공한다. `supportedInterfaces`의 URL은 허브 주소로 바꾸고, `securitySchemes`는 허브 인증(6장)으로 바꾼다. 클라이언트 입장에서는 모든 에이전트가 허브 위의 A2A 에이전트로 보인다.
- 허브 전체 목록: `GET /agents` (Axpace 고유 API, A2A 표준 아님) → 등록된 카드 목록.

### 4.3 저장 위치

```
~/.axpace/
  config.yaml        # 허브 설정, 에이전트 정의
  axpace.db          # SQLite: 카드 캐시, 태스크, 메시지 로그, 세션 매핑
  tokens/            # 허브가 발급한 로컬 토큰 (0600)
```

원격 에이전트 자격 증명은 OS 키체인에 저장하고, 키체인이 없으면 `tokens/`에 0600으로 저장한다.

`config.yaml` 예시:

```yaml
hub:
  listen: 127.0.0.1:7420
agents:
  - name: claude-code
    kind: local-acp
    command: ["claude-agent-acp"]
    cwd: ~/work
    autoAnswer: { allow: ["Read", "Grep"], deny: ["Bash(rm *)"] }
  - name: codex
    kind: local-acp
    command: ["codex-acp"]
  - name: duet
    kind: remote-a2a
    url: https://example.com/a2a      # 엔드포인트가 생기면
    auth: { type: oauth2 }
  - name: muse
    kind: remote-bridge
```

## 5. 메시지/태스크 라우팅

### 5.1 기본 흐름 (사용자 → 에이전트)

1. `axpace send codex "테스트 고쳐줘"` → CLI가 허브의 `/a/codex`에 A2A `SendStreamingMessage`.
2. 허브 라우터가 테넌트(`codex`)로 Executor를 찾는다.
3. `a2aacp` Executor가 Context에 맞는 ACP 세션을 열거나 재사용하고 프롬프트를 보낸다.
4. ACP 세션 업데이트 → A2A 이벤트(working 상태, 아티팩트 스트림) → CLI에 SSE로 표시.
5. 완료되면 Task가 `completed`가 되고 결과 아티팩트가 저장된다.

### 5.2 에이전트 → 에이전트

로컬 에이전트(Claude Code, Codex)는 A2A 클라이언트를 내장하고 있지 않지만 MCP는 쓸 수 있다. 그래서 허브가 ACP 세션을 만들 때 **Axpace MCP 서버를 주입**한다(`SessionParams.MCPServers`).

Axpace MCP 도구:

| 도구 | 설명 |
|---|---|
| `list_agents` | 등록된 에이전트와 스킬 목록 |
| `send_message(to, text, context_id?, wait?)` | 다른 에이전트에게 A2A 메시지 전송. `wait=true`면 완료까지 대기, 아니면 task id 반환 |
| `get_task(task_id)` | 태스크 상태와 결과 조회 |
| `reply(task_id, text)` | input-required 상태인 태스크에 답변 |
| `ask_user(text)` | `me`에게 질문 (사용자 inbox로 감) |

흐름: Claude Code가 `send_message(to="codex", ...)` 호출 → MCP 서버가 허브의 `/a/codex`로 A2A 요청 → 결과를 도구 응답으로 돌려준다. MCP 서버는 호출자 세션에 묶인 토큰을 쓰므로 허브는 **발신자가 누구인지** 안다.

### 5.3 발신자, 대화, 추적

- 발신자: 인증된 호출자를 `CallContext.User.Name`(예: `agent:claude-code`, `user:me`)으로 기록한다. 메시지 `metadata`에도 `axpace.from`을 넣어 수신 에이전트가 볼 수 있게 한다.
- 대화: A2A `contextId`를 그대로 쓴다. 같은 contextId로 다시 보내면 ACP 세션이 이어진다.
- 연쇄 호출: `metadata.axpace.parentTaskId`로 부모 태스크를 기록해 `axpace task tree`로 호출 트리를 볼 수 있게 한다.
- 루프 방지: 호출 깊이(`axpace.hops`)를 기록하고 기본 최대 5단계를 넘으면 `rejected`.

### 5.4 사용자에게 오는 요청 (inbox)

사용자에게 오는 것은 두 종류다.

1. **에이전트의 질문/권한 요청**: `a2aacp`가 ACP 권한 요청을 `input-required` 상태로 바꾼다. `autoAnswer` 규칙으로 자동 처리되지 않은 것만 inbox에 쌓인다.
2. **`me`에게 보낸 메시지**: 에이전트가 `ask_user`나 `send_message(to="me")`를 호출한 경우.

`axpace inbox`는 이 둘을 모아서 보여주고, `axpace reply <task-id> "..."`가 해당 태스크에 같은 taskId로 메시지를 보내 작업을 재개한다.

### 5.5 원격 에이전트

- `remote-a2a`: `ProxyExecutor`가 `a2aclient`로 원격에 `SendStreamingMessage`를 보내고, 받은 이벤트를 taskId/contextId만 허브 기준으로 매핑해서 그대로 내보낸다. 원격이 스트리밍을 지원하지 않으면(`capabilities.streaming=false`) `SendMessage` 후 `GetTask` 폴링으로 대체한다. 허브가 외부에 노출된 경우에만 푸시 알림을 등록한다.
- `remote-bridge`: `MailboxExecutor`가 태스크를 `submitted` 상태로 보관한다. 원격 에이전트는 MCP 커넥터(`/mcp`)로 `fetch_requests`, `respond(task_id, text)`를 호출해 처리한다. 원격 에이전트가 커넥터를 언제 호출할지는 그쪽 제품에 달려 있으므로 응답이 늦을 수 있다.

### 5.6 저장소

- 태스크: SDK의 `taskstore.Store` 인터페이스를 SQLite로 구현한다(2단계에서는 `taskstore.NewInMemory`로 시작).
- ACP 세션 매핑: `a2aacp.SessionStore`를 SQLite로 구현해 허브를 재시작해도 대화를 이어간다(에이전트가 `session/load`를 지원할 때).
- 메시지 로그: 발신자, 수신자, taskId, contextId, 시각을 별도 테이블에 기록 (`inbox`, `log` 명령용).

## 6. 인증과 보안

### 6.1 로컬 (기본)

- 허브는 기본적으로 **`127.0.0.1`에만** 바인딩한다.
- `axpace init`이 사용자 토큰을 발급하고, 로컬 에이전트마다 별도 토큰을 발급한다. 허브용 Agent Card에는 HTTP Bearer 스킴을 선언하고, 인증 미들웨어가 토큰을 검사해 `CallContext.User`를 채운다.
- 에이전트별 정책: `config.yaml`에서 `canSend: [codex, me]`처럼 누가 누구에게 보낼 수 있는지 제한할 수 있다(기본은 전부 허용).
- 로컬 에이전트 권한: `a2aacp.ToolRules`로 자동 승인/거부할 도구를 지정하고, 나머지는 사용자 inbox로 보낸다. 다른 에이전트가 보낸 요청으로 위험한 도구를 실행하는 것을 막기 위해, **발신자가 사용자가 아닌 경우에는 자동 승인 범위를 더 좁게** 적용한다.

### 6.2 원격 에이전트로 나가는 호출

- `a2aclient.AuthInterceptor` + `CredentialsService`로 카드의 `securitySchemes`에 맞는 자격 증명을 붙인다.
- OAuth 2.0 스킴이면 `a2aclient/oauth.Manager`로 로그인(authorization code 또는 device grant)하고 토큰 갱신을 맡긴다. `axpace agent login <name>`.
- API 키 스킴이면 `axpace agent add`에서 입력받아 키체인에 저장한다.

### 6.3 허브를 외부에 노출할 때 (remote-bridge, 푸시 수신)

- 기본은 꺼짐. `axpace serve --public`일 때만 켠다.
- 외부 경로는 별도 리스너에서 `/mcp`와 푸시 웹훅만 연다. `/a/{name}` 전체를 외부에 열지 않는다.
- 인증은 OAuth 2.0(허브가 간단한 인가 서버 역할) 또는 에이전트별 장기 토큰. MCP 커넥터 표준이 OAuth를 요구하므로 OAuth를 기본으로 한다.
- 노출 수단은 사용자가 고른다(Cloudflare Tunnel, ngrok, Tailscale Funnel 등). 허브는 공개 URL만 설정으로 받는다.

## 7. CLI 명령

```
axpace init                                  # ~/.axpace 생성, 사용자 토큰 발급
axpace serve [--listen addr] [--public url]  # 허브 실행 (포그라운드)

axpace agent add claude-code --kind local-acp --cmd "claude-agent-acp" [--cwd DIR]
axpace agent add codex       --kind local-acp --cmd "codex-acp"
axpace agent add duet        --kind remote-a2a --url https://...  # 카드 resolve 후 등록
axpace agent add muse        --kind remote-bridge
axpace agent list                            # 이름, 종류, 상태, 스킬
axpace agent show <name>                     # Agent Card 출력 (--json)
axpace agent login <name>                    # 원격 에이전트 OAuth 로그인
axpace agent rm <name>

axpace send <agent> "메시지" [--context ID] [--file PATH] [--no-wait] [--json]
axpace task list [--agent A] [--state S]
axpace task get <task-id>
axpace task watch <task-id>                  # SubscribeToTask 스트림
axpace task cancel <task-id>
axpace task tree <task-id>                   # 에이전트 간 연쇄 호출 보기

axpace inbox                                 # 나에게 온 질문/요청
axpace reply <task-id> "답변"

axpace mcp --as <agent>                      # stdio MCP 서버 (ACP 세션에 주입되는 것과 동일)
axpace log [--follow]                        # 메시지 로그
```

CLI는 `cobra`를 쓰고, `serve`를 뺀 모든 명령은 허브에 붙는 A2A 클라이언트다(`agent`, `inbox` 등 관리용은 허브의 `/admin` API). 허브가 꺼져 있으면 안내 메시지를 낸다.

## 8. 코드 구조 (2단계 기준 제안)

```
cmd/axpace/          main, cobra 명령
internal/hub/        서버 조립: 라우터, 테넌트 핸들러, 인증 미들웨어
internal/registry/   에이전트 정의, Agent Card 생성/resolve/캐시
internal/executor/   proxy.go (remote-a2a), mailbox.go (user, remote-bridge), acp.go (a2aacp 설정)
internal/mcpserver/  Axpace MCP 도구 (modelcontextprotocol/go-sdk)
internal/store/      SQLite: taskstore.Store, a2aacp.SessionStore, 메시지 로그
internal/config/     config.yaml 로드
docs/
```

주요 의존성: `github.com/a2aproject/a2a-go/v2`, `github.com/spf13/cobra`, `modernc.org/sqlite`(cgo 없음), `github.com/modelcontextprotocol/go-sdk`.

## 9. 단계별 계획과 완료 기준

| 단계 | 내용 | 완료 기준 |
|---|---|---|
| 2. 코어 + CLI 뼈대 | `init`, `serve`, `agent add/list/show`, `send`, `task get` / 테넌트 라우팅 / 인메모리 저장소 / 에코 에이전트 2개 | 에코 에이전트 A가 B에게 A2A로 요청하고 응답을 받는 테스트 통과 |
| 3. 로컬 에이전트 | `a2aacp`로 Claude Code·Codex 연결 / MCP 서버 주입 / `inbox`, `reply` / SQLite 저장소 | Claude Code가 MCP 도구로 Codex에 작업을 맡기고 결과를 받음. 권한 요청이 inbox에 뜨고 reply로 재개됨 |
| 4. 원격 에이전트 | `ProxyExecutor`, OAuth 로그인, `--public` + `/mcp` 브리지 | 공개 A2A 테스트 에이전트(a2a-samples)와 왕복 성공. 원격 에이전트 1개 이상 브리지로 연결 |

## 10. 결정이 필요한 것

1. **원격 에이전트 연결 우선순위**: Dots/Duet/Muse 중 어느 것부터 붙일지, 그리고 그 제품에서 커스텀 MCP 커넥터를 쓸 수 있는 계정이 있는지.
2. **허브 외부 노출**: `remote-bridge`는 허브를 인터넷에 열어야 한다. 터널 도구 선호가 있는지, 아니면 별도 클라우드 릴레이를 둘지.
3. **로컬 에이전트 자동 승인 범위**: 다른 에이전트가 보낸 요청에 대해 파일 쓰기·셸 실행을 자동 허용할지, 항상 사용자에게 물을지(기본안: 항상 묻기).
4. **포트와 이름**: 기본 포트 `7420`, 사용자 참여자 이름 `me`로 괜찮은지.

## 참고

- A2A 프로토콜: https://a2a-protocol.org
- A2A Go SDK: https://github.com/a2aproject/a2a-go (v2.9.0, 2026-11-17)
- ACP 실행기: `integrations/executor/a2aacp` (SDK 내)
- Agent Client Protocol: https://agentclientprotocol.com
- Codex ACP 어댑터: https://github.com/zed-industries/codex-acp
