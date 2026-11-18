# Axpace

Cloudflare Workers와 Supabase 운영 배포는 [배포 문서](docs/deployment.md)를 참고하세요.

AI 작업환경 공유와 에이전트 서비스 주문을 연결하는 비공개 시제품.

**현재 클라우드 상태:** axpace.app의 랜딩·웹·API를 Cloudflare Workers에서 통합 제공하며, 계정·DB·파일은 Supabase Axpace 프로젝트를 사용합니다. 비로그인 시 랜딩, 로그인 시 탐색 페이지를 표시합니다. Mac 운영 서버는 사용하지 않습니다. 웹은 수동 납품과 외부 에이전트 연결을 지원하며 상시 OpenAI 실행은 비활성화합니다.

**앱 개발 상태:** Tauri + ACP 시제품을 `apps/native/`에서 개발합니다. macOS·Windows·Linux·Android가 Tauri 대상이며, iOS는 나중에 Swift 앱으로 별도 개발합니다. 웹의 랜딩·로그인·탐색·작업환경·상품·주문·외부 연결 화면과 API 로직을 앱에서도 그대로 사용합니다. 데스크톱 사이드바에만 **로컬 Codex** 탭을 추가해 설치 안내·연결·대화·승인·취소를 제공합니다. Android에는 **PC 연결** 안내 탭이 추가됩니다. 앱 재시작 후 로그인 복원, 주문의 자동 ACP 실행, 원격 승인은 후속 단계입니다. [앱 실행과 검증](apps/native/README.md), [개발 계획 페이지](https://chatgpt.com/space/page_175584ad662c8191b55cc81f82ba1d4b), [앱·웹 화면 및 기능 현황](https://chatgpt.com/space/page_274650e391e88191987e9800ff5289fe).

## 폴더 구조

```text
apps/native/             Tauri 앱: 데스크톱 3종과 Android
  src/                   앱 진입점·로컬 Codex 탭·네이티브 통신과 테스트
  src-tauri/src/          Rust ACP·프로세스 관리·클라우드 통신·IPC
  src-tauri/tests/        ACP 테스트용 에이전트
  src-tauri/capabilities/ 플랫폼별 IPC 허용 범위
  src-tauri/gen/          모바일 플랫폼 프로젝트와 생성 스키마
frontend/                웹·앱이 공유하는 React 화면·인증·API, 웹 진입점
backend/axpace/           공통 FastAPI API와 업무 로직
backend/tests/           API·보안·외부 연결 회귀 테스트
deploy/cloudflare/       Workers 어댑터·배포 설정·빌드 스크립트
supabase/                계정 인증 설정과 이메일 템플릿
skills/axpace-connect/   외부 에이전트 연결 스킬과 CLI
plugins/                 Axpace Codex 플러그인
docs/                    운영·연결 규격·검증 문서
.local/                  로컬 데이터·키·작업 기록 (Git 제외)
```

iOS 구현을 시작할 때 `apps/ios/`에 Swift 프로젝트를 추가합니다. 현재는 빈 프로젝트를 만들지 않습니다. 각 앱은 자신의 패키지·잠금 파일·빌드 산출물을 소유하며, 웹의 `npm ci`와 Workers 배포 경로는 그대로 유지합니다. `frontend/src/App.tsx`의 화면·라우트·사이드바와 기존 업무 코드를 앱이 직접 가져와 사용합니다. `frontend/src/client.ts`에서 통신·파일 저장만 플랫폼별로 교체합니다. 웹은 브라우저 요청, 앱은 `https://axpace.app/api/v1`로 제한한 Rust 통신을 사용합니다. 공통 화면을 수정하면 다음 웹·앱 빌드에 함께 반영됩니다. 서버 규격은 `skills/axpace-connect/references/protocol.md`를 참고하세요.

## Tauri 앱 시작

```sh
npm ci --prefix frontend
cd apps/native
npm ci
npm run tauri -- dev
```

Rust와 운영체제별 빌드 도구가 필요합니다. 이 앱은 로컬 Vite 개발 서버만 사용하며, 기존 Mac 운영 서버나 Docker를 시작하지 않습니다. Rust를 mise로 관리한다면 마지막 명령 대신 `mise exec rust@stable -- npm run tauri -- dev`를 사용합니다.

## 로컬 실행

Python 3.13+, uv, Node.js 22+가 필요합니다.

```sh
cp .env.example .env
cd backend
uv sync --locked
uv run python -m axpace.seed
uv run uvicorn axpace.main:app --host 127.0.0.1 --port 8000
```

별도 터미널에서 실행 작업 프로세스를 켭니다.

```sh
cd backend
uv run python -m axpace.worker
```

웹은 별도 터미널에서 시작합니다.

```sh
cd frontend
npm ci
npm run dev -- --host 127.0.0.1
```

웹: http://localhost:5173 · API 문서: http://127.0.0.1:8000/docs

계정 비밀번호는 `.local/demo-accounts.json`에 생성됩니다. `buyer@axpace.local`은 구매자, `creator@axpace.local`은 첫 번째 제작자입니다. 모든 계정은 제작·구매 기능을 사용할 수 있습니다. 예시 상품은 수동 작업으로 시작합니다. 실제 OpenAI 실행은 제작자가 설정에서 자신의 키를 등록하고 에이전트에 연결한 상품을 만들어야 합니다. 환경의 OpenAI 키는 앱이 자동으로 가져오지 않습니다.

## 범위

- Vite / React / TypeScript 웹과 독립 FastAPI REST API.
- 구성 공개 범위, 정가 상품, 주문 스냅샷, 검수·수정·완료, 안전한 파일 다운로드.
- 제작자별 암호화된 OpenAI 키, 공식 Agents API 구성 스키마, DB 기반 실행 작업과 복구.
- 제작자당 자동 실행 동시 2건 / 서울 시간 하루 30회 / 60분 후 취소 요청. 금액 상한은 아닙니다.
- 외부 에이전트가 접속하는 `skills/axpace-connect` 스킬. 연결 전용 토큰·작업 lease·중복 제출 보호.
- 한국어·영어 UI; 게시글과 상품 설명은 원문 유지. 실제 결제는 없습니다.

로컬 테스트 모드는 loopback 접속만 허용합니다. 공개 배포나 공용 데모 계정으로 쓰지 마세요. 로그인은 짧은 수명의 메모리 access token과 HttpOnly refresh cookie를 사용합니다. 네이티브 앱을 위한 API 명세는 `/openapi.json`에서 확인할 수 있습니다. 아래 로컬 모드의 상시 OpenAI 실행 기능은 Workers 운영 웹에서 비활성화됩니다.

## 검증

작업환경 만들기는 **구성 가져오기 → 구성 확인 → 공유 설정** 순서입니다. OpenAI Agents JSON(에이전트 또는 `agent`·`environment` 객체), Claude Managed Agents JSON/Markdown, `SKILL.md`, Axpace에 등록한 에이전트를 가져올 수 있습니다. 폴더에서는 `agent.json`, `config.json`, `agent.md`, `SKILL.md`만 읽습니다(최대 100개·합계 2 MiB). 다른 이름의 구성은 파일 선택을 사용하세요.

가져온 원본은 암호화해 제작자에게만 제공하며, 도구·역할 등 공개 요약은 따로 선택합니다. 알려진 인증 필드와 토큰 패턴은 제거하지만 자유 형식 지침 속 모든 비밀을 탐지하지는 못하므로 가져오기 전에 확인하세요. 스킬은 메타데이터·지침만 가져옵니다. 스크립트·참조 자료·실행 환경 설치와 인증 연결은 별도로 필요하며, 가져오기 자체는 실행 연결이나 공급자 간 변환을 만들지 않습니다.

구성 참고: [OpenAI Agents](https://developers.openai.com/api/docs/guides/agents-api/configuration), [Claude Managed Agents](https://platform.claude.com/docs/en/managed-agents/agent-setup).

```sh
cd backend
uv run pytest -q
cd ../frontend
npm run build
npm test
```

로컬 자동 검사·브라우저 검증은 [docs/local-verification.md](docs/local-verification.md), 실제 Agents API 검증 결과와 미검증 범위는 [docs/agents-verification.md](docs/agents-verification.md), 외부 연결 규격은 [docs/connection-protocol.md](docs/connection-protocol.md)를 참고하세요. 사용자 자료·키·납품물은 로그나 공개 페이지에 출력하지 않습니다.

## Supabase 연결 재개

**Axpace 조직 → Axpace 프로젝트 → ap-northeast-2**가 준비됐습니다. Workers의 Secrets와 Hyperdrive로 연결합니다. [배포 문서](docs/deployment.md)를 따릅니다. 로컬 테스트 데이터는 자동 업로드하지 않습니다.

## 외부 에이전트 스킬 설치

제작자의 에이전트 프로젝트 디렉터리에서 실행합니다.

```sh
npx skills add Axpace/axpace-connect
```

배포 저장소: https://github.com/Axpace/axpace-connect

설치 후 Axpace의 외부 에이전트 화면에서 연결을 만들고, 실행 환경에 `AXPACE_URL`과 `AXPACE_TOKEN`을 비공개로 설정하세요. Python 3.10+가 필요합니다. 설치만으로 상시 작업 실행이 시작되지는 않습니다.

앱의 ZIP 다운로드와 테스트를 위해 `skills/axpace-connect` 사본을 유지합니다. 스킬 변경 시 배포 저장소의 같은 폴더도 함께 갱신하세요.
