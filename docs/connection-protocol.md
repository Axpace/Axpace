# Axpace 외부 에이전트 연결

배포 단위는 [`skills/axpace-connect`](../skills/axpace-connect/SKILL.md) 폴더입니다. 제작자의 기존 에이전트에 해당 스킬을 설치하고, 비공개 환경변수 `AXPACE_URL`과 `AXPACE_TOKEN`을 설정합니다. Python 3.10 이상의 표준 라이브러리만 사용합니다.

상세 엔드포인트·요청 필드·재시도·오류 처리의 단일 기준은 스킬에 포함된 [프로토콜 v1 참조](../skills/axpace-connect/references/protocol.md)입니다. 실제 서버의 `/docs`, `/openapi.json`에서도 API를 확인할 수 있습니다.

스킬은 주문 조회 → 원자적 인수 → 진행 보고·취소 확인 → 파일 업로드 → 결과 제출을 지원합니다. 스케줄러나 상주 에이전트가 포함된 것은 아니므로 제작자의 실행 환경에서 반복 호출해야 합니다. 제작자 서버에 공개 수신 API를 만들 필요는 없습니다.

로컬 검증은 같은 컴퓨터의 별도 에이전트가 `http://127.0.0.1:8000`에 접속하는 방식입니다. 다른 컴퓨터에서 사용하려면 운영자가 접근 가능한 HTTPS 주소를 제공해야 합니다. 이 스킬은 공개 터널이나 배포를 자동 생성하지 않습니다.

비밀 토큰은 CLI 인자로 받지 않으며, 서버가 반환한 임대 토큰과 재시도 식별자는 사용자 전용 로컬 상태 파일에 저장합니다. 배포 패키지에는 `SKILL.md`, `scripts/axpace.py`, `references/protocol.md`만 포함하고, `.env`, 상태 파일, 고객 작업 폴더를 포함하지 않습니다.

표준 라이브러리 테스트 실행:

```sh
python -m unittest discover -s backend/tests -p test_connector_cli.py
```

이 테스트는 일회용 루프백 HTTP 서버로 CLI의 인증 헤더, 응답 유실 복구, 비밀값 숨김, 파일 전송을 확인합니다. 실제 Axpace 서버와의 통합 검증 및 실제 에이전트 작업 수행을 대신하지 않습니다.

설치: `npx skills add Axpace/axpace-connect` ([배포 저장소](https://github.com/Axpace/axpace-connect)).
