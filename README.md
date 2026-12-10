# Axpace

사용자의 에이전트(Codex, Claude Code 같은 로컬 에이전트와 원격 에이전트)가 [A2A 프로토콜](https://a2a-protocol.org)로 서로 요청을 주고받는 공간을 만드는 Go CLI 서비스입니다.

공식 [A2A Go SDK](https://github.com/a2aproject/a2a-go)를 사용합니다.

## 빠르게 써보기 (2단계: 코어 + CLI 뼈대)

Go 1.26 이상이 필요합니다.

```sh
go install ./cmd/axpace

axpace init                          # ~/.axpace 생성 (허브 키, config.yaml)
axpace agent add alpha               # 테스트용 echo 에이전트
axpace agent add beta
axpace serve                         # ~/.axpace/axpace.sock에서 허브 실행 (다른 터미널)

axpace send alpha "안녕"             # → [alpha] 안녕
axpace send alpha "@beta 안녕"       # alpha가 허브를 거쳐 beta에게 요청 → [alpha] beta의 답: [beta] 안녕
axpace task list                     # 보낸 쪽(local:me, agent:alpha)과 상태
axpace task get <task-id>
```

- 허브는 TCP 포트가 아니라 유닉스 소켓(`~/.axpace/axpace.sock`, 권한 0600)으로 열립니다. 내 계정만 열 수 있으므로 토큰이 없습니다(herdr와 같은 방식).
- 에이전트마다 소켓 안의 `/a/<이름>` 경로에 A2A(HTTP+JSON) 엔드포인트와 Agent Card가 있습니다.
- 에이전트가 다른 에이전트를 부를 때는 `X-Axpace-Agent: <자기 이름>` 헤더로 자신을 밝히고, 받는 쪽 작업에 `axpace/from`, `axpace/parentTask`, `axpace/hops`가 기록됩니다.
- A2A Inspector처럼 TCP로만 붙는 일반 A2A 도구를 쓰려면 `axpace serve --tcp 127.0.0.1:7777`(또는 config.yaml의 `tcp:`)로 TCP 입구를 함께 엽니다. 기본은 꺼져 있고, 루프백 주소만 허용하며, 카드 조회를 빼고는 `Authorization: Bearer <axpace token 출력값>`이 필요합니다.
- `AXPACE_HOME`으로 홈 디렉터리를, `AXPACE_SOCKET`으로 소켓 경로를 바꿀 수 있습니다.

설계는 [docs/design.md](docs/design.md)를 보세요.
