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

- [x] **중계 서버 (Relay)**
  - 사용자가 직접 터널을 열지 않아도 허브가 아웃바운드 WebSocket+yamux 연결(`/v1/connect`, EdDSA JWT 인증)만으로 공개 주소(`https://relay.../h/<허브 ID>`) 확보 (`axpace relay serve | use | off | status`, `axpace serve --relay`)
  - 허브 간 프로토콜은 표준 A2A 유지 (SSE 스트리밍·푸시 웹훅·`remote-bridge`·디렉터리 등록 모두 지원)
- [x] **크레딧 정산 & 평판**
  - 양측 허브 Ed25519 서명 영수증(`internal/ledger/receipt.go`)과 SQLite 중앙 원장(`axpace credits serve | use | balance | history | settle | grant`)으로 실제 차감·보상(멱등 정산·잔액 부족 402 차단)
  - `axpace space publish --price <크레딧>` 가격 선언 및 `maxSpend` 검증, 완료 시 자동 영수증 공동 서명·정산
  - 작업 평가(`axpace rate`)를 중앙 디렉터리(`/v1/ratings`, `/v1/reputation`)에 집계해 `axpace find` 후보 정보(`GlobalGood`/`GlobalBad`, `Price`)에 투명하게 반영
- [x] **공식 중앙 디렉터리 운영**
  - 기본 공식 디렉터리 주소(`directory.DefaultURL`, 기본 `https://directory.axpace.dev`, `-ldflags` 오버라이드 가능) 자동 연동, `axpace directory use` 기본 연결, `axpace directory off`(`disabled: true`) 및 `AXPACE_DIRECTORY=off` 비활성화 지원
  - 운영 기능 추가: `/healthz`, `/v1/stats`, 읽기 전용 CORS, IP별 레이트 리밋(`--search-rpm`/`--register-rpm`), SSRF 차단, 장기 만료 허브 자동 정리(`PruneLoop`), 환경변수 설정
  - 배포 매니페스트 및 가이드: [Dockerfile](../Dockerfile), [docker-compose.yml](../docker-compose.yml), [deploy/fly.toml](../deploy/fly.toml), [deploy/axpace-directory.service](../deploy/axpace-directory.service), [docs/directory-hosting.md](directory-hosting.md)
- [x] **OS · 컨테이너 수준 격리**
  - 외부 요청을 처리하는 공개 `claude`/`codex` 스페이스에 `--isolation` (`process` 기본, `sandbox`: macOS `sandbox-exec` / Linux `bwrap`, `container`: Docker/Podman) 지원
  - 컨테이너 모드는 `--read-only`, `--tmpfs /tmp`, `--cap-drop ALL`, `--security-opt no-new-privileges:true`, `--network none|bridge`(기본 `none`), CPU/메모리/PID 한도, `/workspace` 단일 마운트, 화이트리스트 환경 변수 전달(`-e KEY`) 및 작업 취소 시 `rm -f` 정리 적용 (`deploy/Dockerfile.sandbox` 예시 포함)
