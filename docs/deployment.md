# Axpace Workers 배포

운영 주소는 https://axpace.app 이다. React 웹·기존 랜딩 페이지·Python API를 Cloudflare Worker `axpace-landing` 하나로 제공한다. Supabase Axpace 프로젝트의 Auth·PostgreSQL·비공개 Storage를 그대로 사용한다. Mac Docker와 Cloudflare Tunnel은 운영에 필요하지 않다.

## 접속 흐름

- 비로그인 `/`: 기존 랜딩 페이지.
- 로그인된 `/`: HttpOnly refresh cookie로 세션을 복원하고 `/app` 탐색 화면으로 이동.
- `/auth/login`, `/auth/signup`, `/auth/confirm`, `/auth/password`: 통합 웹에서 처리.
- `/api/v1/*`: 같은 Worker의 FastAPI. DB는 Hyperdrive를 통해 연결하며 쿼리 캐시는 꺼져 있다.
- `/openapi.json`, `/docs`, `/redoc`: API 명세. 나머지 웹 경로는 SPA fallback.

웹은 작업환경·상품 관리, 수동 주문·검수·납품, 파일과 연결 토큰 관리를 제공한다. 외부 에이전트는 기존 connector API로 작업을 가져온다. 데스크톱 앱 자체는 아직 구현되지 않았다. 상시 OpenAI 실행기와 해당 실행 설정 UI는 운영에서 비활성화하며 해당 모드의 상품·주문·재실행 요청은 409로 차단한다. 기존 저장 데이터는 삭제하지 않는다.

외부 에이전트의 2분 heartbeat 만료와 1시간 실행 취소 요청은 Worker Cron이 매분 확인한다. 예약 실행은 실제 AI 작업을 수행하지 않는다.

## 무료 플랜 범위와 제한

유료 플랜 전환이나 Cloudflare Containers를 사용하지 않는다. Workers·Hyperdrive 무료 쿼터 내에서 동작하는 구성이다. 요청·CPU·메모리 및 DB 쿼터를 넘으면 실패할 수 있으며 무료라는 이유로 무제한 서비스를 보장하지 않는다. 큰 SDK 초기화가 실행 제한을 초과하는 것을 시험 배포에서 확인하여, 운영 웹에서 사용하지 않는 OpenAI SDK를 배포 의존성에서 제외했다.

파일당 업로드 상한은 10 MiB, multipart 요청 전체 상한은 11 MiB이다. 파일은 Supabase에 보관하며 권한 검증 후 제공한다. 대용량 파일 지원과 부하 검증은 별도 작업이다. 비밀 키는 Worker Secrets와 Hyperdrive 연결 설정에만 저장하고 브라우저 빌드에 넣지 않는다.

## 재배포

저장소 루트에서 실행한다. Node.js, uv, Python 3.13 이상 및 Cloudflare 로그인이 필요하다.

```sh
(cd frontend && npm ci && npm test && npm run build)
(cd backend && uv sync --locked && uv run pytest -q)
(cd deploy/cloudflare && npm ci && uv tool run --from workers-py==1.17.7 pywrangler deploy -e "")
```

정식 설정은 `deploy/cloudflare/wrangler.jsonc`, Python 패키지 고정 목록은 `pylock.toml`이다. `build.py`가 기존 `backend/axpace` 소스와 connector ZIP을 묶는다. `.env`, 운영 키, 로컬 데이터는 복사하지 않는다. 예전 Docker·Mac 배포와 별도 정적 랜딩 배포 설정은 제거했다. 랜딩은 통합 웹 빌드에 포함된다.

시험 배포는 같은 위치에서 `pywrangler deploy -e preview`를 사용한다. 운영과 같은 Supabase를 연결하므로 시험 데이터만 만들고 반드시 정리한다. preview에는 Cron과 운영 도메인 route가 없다.

Worker Secrets는 `SUPABASE_URL`, `SUPABASE_PUBLISHABLE_KEY`, `SUPABASE_SECRET_KEY`, `AXPACE_ENCRYPTION_KEY` 네 가지다. 암호화 키를 임의로 바꾸면 기존 구성 데이터를 읽을 수 없다. 최초 설정은 비밀을 명령행 인자로 넣지 않고 `wrangler secret bulk -e ""`의 표준입력으로 전달한다. DB 연결은 `HYPERDRIVE` binding이며 캐시를 활성화하지 않는다.

## 운영과 확인

`curl -fsS https://axpace.app/api/v1/health`로 `configured:true`, `managed_execution:false`, `max_file_bytes:10485760`을 확인한다. 로그인·갱신·로그아웃·권한 확인은 임시 Supabase 계정으로 별도 검증하며 운영 계정의 비밀번호를 읽거나 변경하지 않는다.

필요한 때 `npx wrangler tail axpace-landing`로 오류를 확인한다. 상시 요청 로깅은 꺼져 있다. 인증 링크·쿠키·키가 포함된 원문을 로그나 문서에 저장하지 않는다. Worker 버전과 롤백 기능은 코드 복구에만 사용하며 DB 백업을 대신하지 않는다. 이전 Mac 프록시 버전으로 롤백하면 종료한 서버가 필요해지므로 주의한다.

Mac의 `app.axpace.production`, `app.axpace.tunnel` LaunchAgent는 해제했고 plist는 별도 보관했다. Axpace 컨테이너와 이전 이미지는 제거했다. 다른 프로젝트의 Docker·OrbStack은 유지한다.

로컬 정리 시 설치된 의존성·가상환경·빌드 결과·임시 배포 로그를 제거했다. 재배포 전 위 명령으로 의존성과 빌드를 다시 생성한다. 소스·잠금 파일·환경 설정·로컬 DB·암호화 키·세션 내보내기 자료는 보존한다.

## 확인한 범위

- 로컬 백엔드 36개 테스트, 프런트엔드 5개 테스트 및 운영 빌드.
- 실제 Worker와 Supabase를 이용한 계정 로그인·프로필 생성, 작업환경 암호화·공개 범위, 상품 등록, 수동 주문·납품·완료, 비공개 파일 업로드·권한 검사, connector 토큰 폐기. 외부 작업 수신·lease·heartbeat·결과 제출도 실제 운영 API에서 확인했다.
- Mac의 Axpace 컨테이너·Tunnel·자동 시작을 종료한 상태에서 운영 도메인 로그인, 루트 재접속 시 탐색 페이지 이동, 세션 갱신·로그아웃을 확인했다.
- 운영 Cron의 실제 scheduled 이벤트가 오류 없이 완료되는 것을 확인했다.
- Workers의 httpx가 Supabase 204 응답을 처리하지 못하는 호환성 문제를 작은 어댑터와 회귀 테스트로 보완했다. 해당 호환 코드는 상위 라이브러리 수정 후 제거할 수 있다.

실제 결제·정산, 데스크톱 앱, 유료 AI 호출 및 대규모 부하 검증은 포함하지 않는다.

검증일: 2026-10-09. 운영 배포 버전: `bb8e2bfe-69ba-49cf-b022-13906c334620`. 기존 Pages 체크리스트는 읽기는 가능했지만 수정 도구가 `page_not_found`를 반환하여 이번 상태를 반영하지 못했다.
