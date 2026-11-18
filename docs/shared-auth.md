# Axpace 공통 계정

2026-10-08 구현. 계정은 Axpace Supabase Auth (`riaskzxshhhaedqdeejy`)에서 관리하고 앱별 로그인 세션은 분리한다. terrarium 데이터와 Edge Function은 기존 프로젝트 (`lyqbzhcgwhnksqymgwbs`)에 유지한다.

## 가입과 로그인

- `/auth/signup`: 이메일·12자 이상 비밀번호·표시 이름으로 가입. 인증이 필요한 경우 메일이 발송된다는 동일한 안내를 사용한다.
- `POST /api/v1/auth/signup`, `POST /api/v1/auth/resend`: 허용 Origin만 받으며 가입/재발송 합산 IP당 5분 3회 제한. Supabase 자체 발송 제한도 적용된다. 현재 API 제한은 기존 서버의 프로세스 메모리 방식이므로 여러 워커에서는 Supabase 제한을 최종 경계로 사용한다.
- `/auth/confirm`: 확인 버튼을 누른 뒤 링크를 검증하고 로그인으로 안내한다. 토큰은 URL에서 즉시 제거하고 저장하지 않는다.
- 기존 로그인·갱신·복구·사용자 조회는 인증된 이메일의 Auth UUID로 프로필을 생성한다. 이메일이 같아도 UUID가 다르면 자동 연결하지 않는다. 표시 이름은 표시 용도로만 사용하고 권한에는 사용하지 않는다.
- 각 앱의 로그아웃은 `scope=local`이다. terrarium은 앱·인증 프로젝트·격리 테스트 폴더로 구분한 Keychain 항목을 사용한다.

## terrarium

클라이언트 설정의 `authUrl`/`authPublishableKey`는 Axpace 로그인·갱신·로그아웃 전용이다. `url`/`publishableKey`는 terrarium 서비스 전용이다. 공개 키만 클라이언트에 포함한다.

Edge Function은 Axpace `/auth/v1/user`로 토큰을 검증하고 인증 완료된 일반 계정만 허용한다. 서버 키로 이용자 행을 `ON CONFLICT DO NOTHING` 방식으로 생성하여 관리자 역할을 덮어쓰지 않는다. 기존 terrarium 토큰은 거절한다. 가입자는 일반 사용자 한도(하루 30회, 자동 대화 최대 10회, 서비스 전체 1,000회)를 적용받는다.

terrarium의 이용자 UUID는 외부 Axpace ID이므로 로컬 `auth.users` 외래 키를 제거했다. 음성 미리듣기 기록은 이용자 테이블을 참조한다. 외부 계정 삭제 시 terrarium 기록은 자동 삭제되지 않으므로 별도 운영 정리가 필요하다.

## 전환 및 복구

사용자가 두 계정의 소유 관계를 확인한 뒤 기존 관리자 ID를 Axpace ID로 연결했다. 관리자 역할, 대화 기록 43건과 음성 미리듣기 기록 7건을 보존했다. 기존 Auth 사용자와 비밀번호는 삭제하거나 복사하지 않았다.

전환 전 함수 버전 9, 관련 테이블 데이터·외래 키 정의는 Git 제외 폴더 `.local/auth-rollout/`에 보관한다. 신규 클라우드 함수는 Axpace 토큰만 허용한다. 구버전 terrarium 앱은 업데이트하고 다시 로그인해야 한다.

복구가 필요하면 먼저 대화 서비스를 중지하고 현재 데이터를 추가 백업한다. 이전 함수 소스를 복원하고 승인된 ID 매핑을 역변환한다. 신규 Axpace 이용자의 기록은 별도 보존한 뒤 기존 외래 키를 복원한다. 전환 전 스냅샷으로 전체 테이블을 덮어써서 신규 기록을 잃지 않는다. Axpace 공개 가입을 닫고 이전 Mac 앱을 복원한 뒤 기존 토큰으로 확인하고 서비스를 재개한다.

## 운영상 남은 조건

- Supabase 공개 가입, 이메일 인증, 비밀번호 최소 12자, 확인/복구 리디렉션 주소는 적용 확인했다.
- Resend SMTP(`smtp.resend.com:465`, `login@axpace.app`, 발신자 Axpace) 설정을 확인했고 `supabase/templates/confirmation.html`을 적용했다.
- `https://axpace.app`은 Cloudflare Workers에서 웹과 API를 제공하며 운영 Site URL도 이 주소를 사용한다. Mac Docker와 Cloudflare Tunnel은 운영에서 제외했다. 기존 메일 DNS는 유지했다. 상세 운영 방법은 [배포 문서](deployment.md)를 따른다.
- 공개 도메인에서 관리자 생성 링크로 인증·로그인·갱신·로그아웃을 검증했다. 일반 사용자의 받은편지함 수신은 아직 검증하지 않았다.

## 검증

Axpace 전체 테스트 32개, 프런트엔드 빌드 및 테스트 2개, terrarium Deno 테스트 15개와 타입 검사 통과. 실제 Auth에서 미인증 로그인 거절, 확인 링크 재사용 거절, 프로필 생성, 로그인·갱신·독립 로그아웃을 확인했다. Unity 격리 Play Mode에서 비밀번호 로그인, 자동 이용 권한, 갱신, Keychain 복원 및 로그아웃을 확인했다. 배포 서버는 유효한 구 terrarium 토큰도 거절한다. 실제 AI 응답 2회와 20개 동시 요청의 한도 처리를 확인했다.

테이블은 RLS와 서버 전용 접근을 유지한다. 보안 advisor의 [정책 없음 INFO](https://supabase.com/docs/guides/database/database-linter?lint=0008_rls_enabled_no_policy)는 의도된 기본 거절이며 기존 [유출 비밀번호 보호 비활성 경고](https://supabase.com/docs/guides/auth/password-security#password-strength-and-leaked-password-protection)는 별도 남아 있다.

Mac Release 재빌드 성공(오류 0), 격리 저장 폴더에서 실행 확인. `Builds/TerrariumRelease.app`을 새 버전으로 교체했고 이전 앱은 `Builds/TerrariumRelease-before-shared-auth.app`에 보관한다. 마지막 Unity 콘솔은 오류 0, Player 원격 제어 설정이 없다는 경고 1건이다. 최초 실행 중 코드 리로드로 발생한 캐릭터 런타임 예외는 Play Mode를 종료하고 격리 폴더로 재시작한 뒤 재발하지 않았다. 첫 빌드의 CLI 시간초과는 detached job으로 재빌드해 해결했다.

terrarium 자체 공개 가입은 비활성화했다. 테스트용 계정·프로필·서비스 기록·로컬 비밀번호 파일은 검증 후 삭제했다. 변경된 Axpace 웹/API는 `https://axpace.app` 운영 주소에 배포했다.
