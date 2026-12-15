# Axpace 로드맵 (중기 · 장기)

현재까지 **Space**(용도별 작업 폴더) 모델, 네이티브 CLI 자동 실행 러너(`claude`, `codex` + 세션 `--resume`), 수동 수령 러너(`mailbox`), **원격 개인 스페이스 & 실시간 통신(5단계)**(`remote-a2a`, `remote-bridge` Streamable HTTP MCP 커넥터, `human` 직접 응답 스페이스, `axpace space login` OAuth/API 키 + OS 키체인 저장, A2A 푸시 웹훅 송·수신), 피어 네트워크(A2A + JWT), 중앙 디렉터리, 재시작 상태 복구, CLI 편의 기능(`task watch/tree`, `tunnel`, `autostart`, `respond`)이 구현되어 있습니다.

---

## 완료된 중기 목표 (5단계: 원격 개인 스페이스 & 실시간 통신)

- [x] **원격 개인 스페이스 연결**
  - `remote-a2a`: 공개 A2A 엔드포인트가 있는 원격 개인 에이전트 연결 (`Proxy` + `auth.ClientInterceptor` + 재시작 복구)
  - `remote-bridge`: A2A가 없는 원격 에이전트가 Streamable HTTP MCP 커넥터(`/bridge/<space>/mcp`, 256-bit Bearer 토큰)로 허브 메일함에 붙어 요청을 처리 (`axpace space bridge`)
  - `human`: 사람이 직접 `inbox`에서 확인하고 `axpace respond [--edit|--file|--ask|--fail]`로 편집·응답하는 스페이스
- [x] **원격 인증 (`axpace space login` / `logout` / `auth`)**
  - Agent Card의 인증 스킴(API Key, HTTP Bearer/Basic, OAuth2 Auth Code + PKCE / Client Credentials / Device Code, OpenID Connect Discovery)에 맞춘 로그인, 자동 토큰 갱신, OS 키체인 저장(macOS Keychain / Linux Secret Service + `0600` 파일 폴백)
- [x] **A2A 푸시 웹훅 송·수신**
  - 공개 URL이 있는 허브에서 `/axpace/push/{task}`(작업별 256-bit 토큰 검증)로 상대 작업 상태·결과를 즉시 수신(폴링은 안전망 폴백으로 유지)
  - 공개 스페이스도 `capabilities.pushNotifications: true` + SQLite `push_configs` + SSRF 차단 가드로 A2A 푸시 알림 발신 지원

---

## 장기 목표 (6단계: 네트워크 인프라 · 크레딧 · 격리)

- **중계 서버 (Relay)**
  - 사용자가 직접 터널을 열지 않아도 허브가 아웃바운드 연결만으로 공개 주소(`https://relay.../h/<허브 ID>`) 확보
  - 허브 간 프로토콜은 표준 A2A 유지
- **크레딧 정산 & 평판**
  - 현재 0원으로 자리만 둔 크레딧의 실제 차감·보상 (중앙 원장, 양측 허브 서명 영수증)
  - 작업 평가(`axpace rate`)를 집계해 디렉터리 검색 및 후보 정보에 반영
- **공식 중앙 디렉터리 운영**
  - 누구나 별도 서버를 띄우지 않고 기본 연결해 공개 스페이스를 등록·탐색할 수 있는 공식 디렉터리 제공
- [x] **OS · 컨테이너 수준 격리**
  - 외부 요청을 처리하는 공개 `claude`/`codex` 스페이스에 `--isolation` (`process` 기본, `sandbox`: macOS `sandbox-exec` / Linux `bwrap`, `container`: Docker/Podman) 지원
  - 컨테이너 모드는 `--read-only`, `--tmpfs /tmp`, `--cap-drop ALL`, `--security-opt no-new-privileges:true`, `--network none|bridge`(기본 `none`), CPU/메모리/PID 한도, `/workspace` 단일 마운트, 화이트리스트 환경 변수 전달(`-e KEY`) 및 작업 취소 시 `kill` 정리 적용 (`deploy/Dockerfile.sandbox` 예시 포함)
