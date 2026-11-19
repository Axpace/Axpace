# Axpace

AI 에이전트 하네스(작업방식·규칙·스킬·도구·설정)를 문서로 공유하고, 다른 사람의 에이전트가 받아서 세팅하는 비공개 시제품.

운영 주소는 https://axpace.app 입니다. 랜딩·웹·API를 Cloudflare Worker 하나에서 제공하고, 계정과 DB는 Supabase Axpace 프로젝트를 씁니다. 배포는 [배포 문서](docs/deployment.md)를 참고하세요.

## 공유 방식

1. **내보내기:** 사용자의 에이전트가 `skills/axpace-harness` 스킬로 자신의 하네스를 `HARNESS.md` 중심의 문서 묶음으로 만듭니다.
2. **올리기:** 사용자 확인을 거쳐 에이전트 연결 토큰으로 업로드합니다. 공개 범위는 작성자가 고릅니다.
   - `public`: 탐색에 노출
   - `unlisted`: ID·링크로만
   - `private`: 본인만
3. **세팅:** 다른 사용자의 에이전트가 같은 스킬로 받아서, 승인한 항목만 자기 환경에 적용합니다.

묶음 형식과 API는 [format.md](skills/axpace-harness/references/format.md)를 참고하세요. 서버는 경로·크기·비밀 패턴을 검사하고, 묶음을 암호화해 저장하며, 다시 올리면 버전을 올립니다.

## 웹

[Astryx](https://astryx.atmeta.com/docs/getting-started) 디자인 시스템으로 만들었고, 문구는 최소화하고 아이콘과 툴팁 중심으로 구성했습니다.
- **비로그인:** 랜딩, 로그인, 회원가입, 이메일 인증, 비밀번호 재설정
- **로그인 후:**
  - 탐색: 검색·카테고리·정렬
  - 하네스 상세: 문서·파일·세팅 안내, ID 복사, 공개 범위, 삭제
  - 내 하네스
  - 에이전트 연결 토큰

상품·주문 기능과 데스크톱(Tauri) 앱은 삭제했습니다. 마지막 상태는 커밋 `9e6cb03`에 남아 있습니다.

## 폴더 구조

```text
frontend/                웹 (Vite + React 19 + Astryx). src/pages 화면, src/lib API·인증·라우터, AGENTS.md에 Astryx 작업 규칙
backend/axpace/           FastAPI API (harness.py: 묶음 검증, main.py: 계정·하네스·토큰 API)
backend/tests/           API·보안·스킬 CLI 회귀 테스트
deploy/cloudflare/       Workers 어댑터·배포 설정·빌드 스크립트
supabase/                계정 인증 설정과 이메일 템플릿
skills/axpace-harness/   하네스 내보내기·게시·가져오기 스킬과 CLI
docs/                    운영·검증 문서
.local/                  로컬 데이터·키 (Git 제외)
```

## 하네스 공유 스킬

```sh
npx skills add Axpace/axpace-harness
```

이 명령은 배포 저장소에 `skills/axpace-harness` 폴더를 올린 뒤에 동작합니다. 그 전에는 웹의 에이전트 연결 화면에서 ZIP으로 받을 수 있습니다.

설치한 다음에는:
1. 같은 화면에서 토큰을 만듭니다.
2. 에이전트 실행 환경에 `AXPACE_TOKEN`을 비공개로 설정합니다. 운영 서버가 아니라면 `AXPACE_URL`도 설정합니다.
3. 에이전트에게 "내 하네스를 Axpace에 올려줘" 또는 "Axpace 하네스 <ID>를 여기에 세팅해줘"라고 요청합니다.

## 로컬 실행

Python 3.13+, uv, Node.js 22+가 필요합니다.

```sh
cp .env.example .env
cd backend
uv sync --locked
uv run python -m axpace.seed
uv run uvicorn axpace.main:app --host 127.0.0.1 --port 8000
```

웹은 별도 터미널에서 시작합니다.

```sh
cd frontend
npm ci
npm run dev
```

- **주소:** 웹 http://localhost:5173, API 문서 http://127.0.0.1:8000/docs
- **테스트 계정:** seed가 계정 3개와 예시 하네스를 만들고, 비밀번호는 `.local/demo-accounts.json`에 생성됩니다.
- **로컬 모드 제한:** loopback 접속만 허용합니다. 공개 배포나 공용 데모 계정으로 쓰지 마세요.
- **로그인 방식:** 짧은 수명의 메모리 access token과 HttpOnly refresh cookie를 씁니다.

## 검증

```sh
cd backend
uv run pytest -q
cd ../frontend
npm test
npm run build
npx astryx doctor --built .
```

브라우저 검증 순서는 [docs/local-verification.md](docs/local-verification.md)를 참고하세요. 사용자 자료와 키는 로그나 공개 페이지에 출력하지 않습니다.
