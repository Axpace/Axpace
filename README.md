# Axpace

AI에게 내 작업환경(쓰는 에이전트, 스킬, MCP, ADE, 에디터, 도구, 작업 방식)을 읽게 해서 **작업환경 카드**로 만들고 공유하는 데스크톱 앱.
최종 목표는 각자의 컴퓨터와 AI로 남의 일을 해 주는 **AI 외주 작업 앱**입니다 ([설계](docs/outsourcing.md)).

## 흐름

1. **읽기:** 앱이 설치된 프로그램·버전을 직접 확인하고, 로컬 AI CLI(`claude` 또는 `codex`)에 `axpace-env-scan` 스킬을 넘겨 설정 파일을 **읽기 전용**으로 살펴보게 합니다.
   - Claude Code: `Read/Glob/Grep`만 허용, `~/.ssh`, `.env`, 키체인 등은 읽기 금지, `--json-schema`로 출력 형식 고정.
   - Codex: `--sandbox read-only`, `--output-schema`.
2. **정리:** 결과는 정해진 스키마의 환경 프로필 JSON입니다. 앱이 비밀값·이메일·홈 경로를 한 번 더 지웁니다.
3. **확인:** 사용자가 제목·소개·태그를 고치고 공개하기 싫은 항목을 뺍니다.
4. **카드:** 앱이 프로필을 A2UI v1.0 메시지로 바꿔 전용 카탈로그로 그립니다. AI가 UI를 직접 만들지 않으므로 공유된 카드에 임의 UI나 링크가 끼어들 수 없습니다.
5. **공유:** Supabase에 올리고 공개 범위를 고릅니다 (`공개` 탐색에 노출 / `링크로만` 카드 ID로만 / `나만`).

같은 스킬을 에이전트에서 직접 실행하고 나온 JSON을 앱에 붙여넣어도 됩니다.

## 폴더

```text
app/                       Tauri 2 데스크톱 앱
  src/                     React 19 UI
    a2ui/                  A2UI 카탈로그(catalog.tsx), 프로필→A2UI 변환(fromProfile.ts), 렌더러
    lib/                   프로필 스키마(zod), 비밀값 제거, Supabase API, Tauri 호출
    pages/                 내 환경(스캔·편집) · 탐색 · 내 카드 · 계정
  src-tauri/src/scan.rs    로컬 사실 수집, claude/codex 실행
skill/axpace-env-scan/     환경 읽기 스킬과 프로필 JSON 스키마 (앱이 빌드 시 포함)
supabase/migrations/       profiles, env_cards 테이블과 RLS
docs/outsourcing.md        AI 외주 작업 설계와 1차 구현 내용
web/                       axpace.app 랜딩 페이지 (Vite + React, stageshow 데모)
```

## 랜딩 페이지 (axpace.app)

Cloudflare Worker `axpace-landing`이 `web/dist`를 정적 파일로 제공합니다(axpace.app, www.axpace.app). 브라우저 주 언어가 한국어면 한국어, 아니면 영어로 보이고 테마도 기기 설정을 따릅니다(`web/src/messages.ts`). 헤더의 **작업환경**(`/explore`)과 **외주**(`/jobs`: 열린 의뢰·작업자 프로필)는 로그인 없이 볼 수 있고, 의뢰·지원·카드 올리기와 대시보드(`/dashboard`)는 로그인 후 씁니다. 웹과 앱은 같은 Supabase 계정·데이터를 씁니다. 인증 메일 링크(`?token_hash=`)는 어느 페이지로 들어와도 웹이 확인합니다. 카드 공유 링크 `https://axpace.app/c/<카드 ID>`는 같은 페이지에서 카드와 세팅 프롬프트를 보여줍니다. 카드 화면은 앱 코드(`app/src/a2ui`, `InstallPanel`)를 그대로 가져다 쓰고, 스타일은 `web/scripts/sync-card-css.mjs`가 빌드 전에 앱 CSS에서 뽑아옵니다(그래서 `app/`에도 `npm install`이 되어 있어야 합니다). 대기 명단은 Supabase `waitlist` 테이블에 저장됩니다(넣기만 가능, 조회는 대시보드에서).

```sh
cd web
cp .env.example .env.local   # 선택: 다른 Supabase 프로젝트, 개발 서버 호스트
npm install
npm run build
npx wrangler deploy
```

## 실행

Node.js 22+, Rust(stable), 그리고 `claude` 또는 `codex` CLI가 필요합니다.

```sh
cd app
cp .env.example .env.local   # Supabase URL과 publishable 키
npm install
npm run tauri dev
```

테스트:

```sh
cd app && npm test                         # 프로필 정규화, 비밀값 제거, A2UI 카드 생성
cd app/src-tauri && cargo test             # 스키마·JSON 추출
cargo test live_claude_scan -- --ignored --nocapture   # 실제 claude로 스캔 (1분 내외, 사용량 소모)
```

## 데이터

- `env_cards`: 카드 한 장 = 프로필 JSON + 제목·소개·태그 + 공개 범위. 목록 조회는 `public`이거나 본인 것만, `unlisted`는 `get_env_card(id)` RPC로만 열립니다.
- `profiles`: 가입 시 트리거로 생성되는 표시 이름.

## 직접 실행하기 (셀프 호스팅)

1. Supabase 프로젝트를 만들고 `supabase/migrations/`를 순서대로 적용합니다 (`supabase db push`).
2. `app/.env.local`, `web/.env.local`에 그 프로젝트의 URL과 publishable 키를 넣습니다.
3. 랜딩을 직접 배포하려면 `web/wrangler.jsonc`의 `account_id`와 `routes`를 자기 Cloudflare 계정·도메인으로 바꿉니다.

## 기여

이슈와 PR 환영합니다. 커밋 전에 `cd app && npm test`, `cd web && npx tsc -b`가 통과하는지 확인해 주세요.
보안 문제는 공개 이슈 대신 GitHub의 **Security › Report a vulnerability**로 알려 주세요.

## 라이선스

[Apache License 2.0](LICENSE). `web/src/kit/`은 Benji Taylor의 Stageshow 키트(MIT, `web/src/kit/LICENSE`)를 가져온 것입니다.
Axpace 이름과 로고(`assets/brand/`)는 상표로서 라이선스에 포함되지 않습니다.
