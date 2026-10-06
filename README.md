# Axpace

AI 작업환경 공유와 에이전트 서비스 주문을 연결하는 비공개 시제품.

**현재 클라우드 상태:** Supabase Axpace 프로젝트 생성은 무료 활성 프로젝트 한도로 거절됐으며, 사용자 선택에 따라 연결을 보류했습니다. 기존 프로젝트는 변경하지 않았습니다. 로컬 모드는 SQLite·로컬 계정·파일 저장으로 동작하며 Supabase 연동을 검증한 것으로 간주하지 않습니다.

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

로컬 테스트 모드는 loopback 접속만 허용합니다. 공개 배포나 공용 데모 계정으로 쓰지 마세요. 로그인은 짧은 수명의 메모리 access token과 HttpOnly refresh cookie를 사용합니다. 네이티브 앱을 위한 API 명세는 `/openapi.json`에서 확인할 수 있습니다.

## 검증

```sh
cd backend
uv run pytest -q
cd ../frontend
npm run build
npm test
```

로컬 자동 검사·브라우저 검증은 [docs/local-verification.md](docs/local-verification.md), 실제 Agents API 검증 결과와 미검증 범위는 [docs/agents-verification.md](docs/agents-verification.md), 외부 연결 규격은 [docs/connection-protocol.md](docs/connection-protocol.md)를 참고하세요. 사용자 자료·키·납품물은 로그나 공개 페이지에 출력하지 않습니다.

## Supabase 연결 재개

무료 프로젝트 한도 해소 후 **Axpace 조직 → Axpace 프로젝트 → ap-northeast-2**로 생성합니다. `.env.example`의 Supabase 설정을 채우고 [docs/supabase-setup.md](docs/supabase-setup.md)를 따릅니다. 로컬 테스트 데이터는 자동 업로드하지 않습니다. DB·Auth·Storage는 실제 프로젝트에서 별도로 통합 검증해야 합니다.

## 외부 에이전트 스킬 설치

제작자의 에이전트 프로젝트 디렉터리에서 실행합니다.

```sh
npx skills add Axpace/axpace-connect
```

배포 저장소: https://github.com/Axpace/axpace-connect

설치 후 Axpace의 외부 에이전트 화면에서 연결을 만들고, 실행 환경에 `AXPACE_URL`과 `AXPACE_TOKEN`을 비공개로 설정하세요. Python 3.10+가 필요합니다. 설치만으로 상시 작업 실행이 시작되지는 않습니다.

앱의 ZIP 다운로드와 테스트를 위해 `skills/axpace-connect` 사본을 유지합니다. 스킬 변경 시 배포 저장소의 같은 폴더도 함께 갱신하세요.
