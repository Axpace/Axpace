# Axpace Session Export

Codex 프로젝트 세션을 작업·모델·추론 강도·도구·스킬 읽기 근거와 재사용 워크플로우로 정리하고 Axpace 구성으로 내보내는 로컬 플러그인입니다. Python 3.10+ 외 의존성은 없습니다.

## 설치와 사용

이 저장소에서:

```sh
codex plugin marketplace add .
codex plugin add axpace-session-export@axpace-local
```

새 Codex 대화를 열고 분석할 프로젝트에서 요청하세요:

> axpace-session-export로 이 프로젝트의 세션을 분석하고 Axpace에 가져올 구성으로 만들어줘.

등록도 원하면 요청에 “Axpace에 등록해줘”를 포함합니다. `AXPACE_URL`과 `AXPACE_ACCESS_TOKEN`(사용자 로그인 access token)이 필요합니다. 외부 작업 연결용 `AXPACE_TOKEN`과 다릅니다. 토큰 없이도 `config.json`을 웹의 구성 가져오기에 넣을 수 있습니다. 설치만으로 분석/업로드하지 않습니다.

상세 실행·출력 형식: [SKILL.md](skills/export-sessions/SKILL.md).

## 범위

- 현재 Git 프로젝트 및 연결된 worktree 경로의 로컬 JSONL 기록. `$CODEX_HOME` 지원.
- 실제 완료 이벤트 우선, 응답 도구 호출 fallback, 호출 ID 중복 제거.
- 단계별 모델/추론 강도, 하위 에이전트 활동, 도구, 플러그인, 성공한 직접 스킬 파일 읽기.
- 별도 LLM 호출 없이 현재 Codex가 근거를 읽어 순서·조건·병렬 단계·재시도·산출물을 정리합니다.
- 원본 로그와 실제 실행 구성은 변경하지 않습니다. 결과는 실행 가능한 Agents API 구성이 아닌 설명용 Axpace 구성입니다.
- 설치 목록으로 실제 사용을 추정하지 않습니다. exec 내부 코드 참조는 실행 횟수에 포함하지 않습니다.
- 로그 형식 변경, 삭제된 기록, 다른 호스트, 과거에 제거된 worktree, 스킬의 간접 읽기는 누락될 수 있습니다. 알 수 없는 모델은 null입니다.
- 요청/결과는 최대 2,000자 발췌이며 원시 도구 인수·출력·추론은 내보내지 않습니다. 알려진 토큰 패턴만 제거하므로 업로드 전 발췌문을 확인하세요.
- 공개 제목·요약은 일반 문구이며 원본 구성은 소유자 전용입니다. 저장된 receipt로 중복 등록을 방지하고, 결과가 불확실한 등록은 자동 재시도하지 않습니다.

## 검증

```sh
python3 plugins/axpace-session-export/tests/check.py
cd backend
uv run pytest -q tests/test_session_export.py
```
