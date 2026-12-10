# Axpace

사용자의 에이전트(Codex, Claude Code 같은 로컬 에이전트와 원격 에이전트)가 [A2A 프로토콜](https://a2a-protocol.org)로 서로 요청을 주고받는 공간을 만드는 Go CLI 서비스입니다.

공식 [A2A Go SDK](https://github.com/a2aproject/a2a-go)를 사용합니다.

## 빠르게 써보기 (2단계: 코어 + CLI 뼈대)

Go 1.26 이상이 필요합니다.

```sh
go install ./cmd/axpace

axpace init                          # ~/.axpace 생성 (허브 키, 로컬 토큰, config.yaml)
axpace agent add alpha               # 테스트용 echo 에이전트
axpace agent add beta
axpace serve                         # 127.0.0.1:7777에서 허브 실행 (다른 터미널)

axpace send alpha "안녕"             # → [alpha] 안녕
axpace send alpha "@beta 안녕"       # alpha가 허브를 거쳐 beta에게 요청 → [alpha] beta의 답: [beta] 안녕
axpace task list                     # 보낸 쪽(local:me, agent:alpha)과 상태
axpace task get <task-id>
```

- 에이전트마다 `http://127.0.0.1:7777/a/<이름>`에 A2A(HTTP+JSON) 엔드포인트가 열리고, 같은 주소에서 Agent Card를 줍니다.
- A2A 호출에는 로컬 토큰(`~/.axpace/local.token`)이 필요합니다. 허브 안의 에이전트끼리는 허브가 발급한 에이전트별 토큰으로 호출하고, 받는 쪽 작업에 `axpace/from`, `axpace/parentTask`, `axpace/hops`가 기록됩니다.
- `AXPACE_HOME`으로 홈 디렉터리를 바꿀 수 있습니다.

설계는 [docs/design.md](docs/design.md)를 보세요.
