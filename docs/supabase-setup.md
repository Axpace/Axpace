# Supabase 연결 상태와 재개 절차

> 2026-11-19: 상품·주문 기능을 제거하고, 빈 테이블 8개(`products`, `orders`, `runs`, `files`, `deliveries`, `order_events`, `agents`, `credentials`)를 마이그레이션 `20261119003705_drop_retired_order_tables`로 삭제했다. 남은 테이블은 `profiles`, `connections`, `environments`, `local_sessions`이다. 아래 기록 중 주문·파일 관련 항목은 과거 상태다.

> 2026-10-08: 공통 계정·공개 가입 구현과 최신 전환 상태는 [shared-auth.md](shared-auth.md)를 따른다. 아래 초대 전용 설정은 초기 구축 당시 기록이다.

2026년 10월 7일 **Axpace 프로젝트 생성과 초기 마이그레이션 적용을 완료했습니다**. 기존 `terrarium` 프로젝트는 변경하지 않았습니다. 서버 호스팅과 배포 방식은 나머지 준비를 마친 뒤 사용자와 결정합니다.

- 프로젝트: [Axpace](https://supabase.com/dashboard/project/riaskzxshhhaedqdeejy), 정상 활성 상태
- 앱 테이블 12개: RLS 활성화, anon/authenticated 직접 접근 권한 없음
- `axpace-private`: 비공개, 서버 키 업로드·다운로드 및 비인증/public 다운로드 차단 검증 완료
- Auth: 공개 회원가입 비활성화. axpace@axpace.app 이메일 인증과 profiles 등록 확인. 비밀번호 해시 존재는 사용자 설정 완료의 증거가 아님. 복구 화면에서 사용자 비밀번호 설정과 실제 앱 로그인 확인 필요
- 서버 전용 `.env.production`: API 키와 새 암호화 키 저장, 권한 0600, Git 제외. `DATABASE_URL` 입력과 실제 PostgreSQL 연결 검증 완료
- 로컬 `.env`는 유지. `.env.production`은 자동 로드되지 않으므로 실행 환경에서 서버 환경변수로 주입해야 함. Vite에 전달하지 않음
- 백엔드 테스트 30개, 프런트엔드 빌드 및 테스트 통과. 실제 클라우드 로그인·주문 통합 검증은 미완료
- 보안 advisor의 `RLS Enabled No Policy` 12건은 서버 전용 접근을 위한 의도된 기본 거부 상태. [설명](https://supabase.com/docs/guides/database/database-linter?lint=0008_rls_enabled_no_policy)

## 연결할 대상

- 조직: Axpace (`umjypvqyvyduozodqkeh`)
- 프로젝트: Axpace
- 리전: Seoul / `ap-northeast-2`
- 초기 생성 도구 비용 안내: 월 $0. 재개 시 당시 요금과 한도를 다시 확인합니다.

## 준비된 경로

1. `.env.production`에 PostgreSQL 서버 연결 문자열 `DATABASE_URL`을 설정합니다. SQLAlchemy용 `postgresql+psycopg://` 접두사와 TLS 설정을 사용합니다. 나머지 API 키와 운영용 암호화 키는 준비됐습니다. 로컬 테스트 encryption.key를 유실하면 로컬에 보관한 제작자 키를 복호화할 수 없습니다.
2. `supabase/migrations/*_axpace_initial.sql` 적용 완료. 모든 앱 테이블은 RLS가 활성화되고 `anon`/`authenticated` Data API 접근은 허용하지 않습니다. FastAPI만 서버 DB 연결을 사용하며 매 요청의 사용자와 행 소유권을 확인합니다. 앱 데이터 접근을 클라이언트 Supabase SDK로 우회하지 않습니다.
3. Auth에서 공개 회원가입을 비활성화하고 초대 계정을 만듭니다. 각각의 Auth UUID와 이메일로 `profiles` 행을 추가합니다. cloud 모드의 `password_hash`는 NULL입니다. 권한 판단은 user_metadata를 사용하지 않습니다.
4. `axpace-private` Storage 버킷은 비공개입니다. FastAPI가 사용자 권한을 확인한 뒤 서버 키로 업로드·다운로드합니다. public URL은 발급하지 않습니다.
5. Supabase 모드에서는 HTTPS로 프런트와 API를 제공해야 refresh cookie가 전달됩니다. 개발용 HTTPS 리버스 프록시 또는 로컬 인증서를 설정합니다. 웹 origin은 `AXPACE_ORIGINS`에 정확히 지정합니다. secret과 DB 주소는 Vite 환경변수에 넣지 않습니다.
6. 계정 두 개로 로그인·주문·파일 소유권을 실제 앱에서 검증합니다. 현재 SQL 권한, PostgreSQL 연결과 운영 프로필 등록, Storage 단독 검증을 완료했습니다.

로컬 테스트 계정·주문·파일은 자동 업로드하지 않습니다. 테스트 seed는 local 모드만 허용합니다. 클라우드 계정 provisioning은 프로젝트가 준비된 후 별도로 실행합니다.

## 데이터 접근 경계

공개 구성도 이 비공개 시제품에서는 로그인한 사용자에게만 표시됩니다. 실행 설정과 자격증명은 별도 테이블에 암호화해 저장합니다. 주문 스냅샷에는 판매 조건만 포함하고 실제 실행 설정은 암호화된 별도 필드에 보존합니다. 고객에게는 검수 전 납품물·원시 도구 인수·실행 지침을 반환하지 않습니다.

## 비밀번호 복구

Site URL을 `http://localhost:5174`로 수정했다. 허용 콜백은 localhost 및 127.0.0.1의 5174 포트 `/auth/password`, 운영 `https://axpace.app/auth/password`다. 공개 배포 시 Site URL을 운영 도메인으로 변경해야 한다.

로그인 화면에서 비밀번호 설정 또는 재설정을 선택한다. 메일 링크의 토큰은 메모리에만 보관하고 URL에서 즉시 제거한다. 계속하기로 인증을 확인한 뒤 12자 이상의 비밀번호를 저장하고 다시 로그인한다. 만료된 링크는 재요청 화면으로 안내한다. 서버는 허용 Origin과 요청 빈도를 검증한다.

무료 플랜 기본 메일 서비스가 템플릿 수정과 추가 발송을 제한했다. `supabase/templates/`는 준비만 됐으며 원격에 적용되지 않았다. 기본 메일 링크에는 미리보기 선소모 방지가 적용되지 않는다. SMTP 또는 플랜 변경은 사용자와 별도로 결정한다.

실제 Supabase 임시 계정으로 복구, 링크 재사용 차단, 비밀번호 변경, 이전 비밀번호 거절, 새 로그인, Secure/HttpOnly 쿠키, 세션 갱신, 로그아웃 검증을 통과했다. 임시 계정은 삭제했다. 운영 계정에는 일회성 복구 화면만 열었으며 비밀번호는 사용자가 입력한다.
