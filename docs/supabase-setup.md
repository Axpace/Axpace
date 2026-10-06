# Supabase 연결 상태와 재개 절차

현재 원격 프로젝트는 **생성되지 않았습니다**. Axpace 조직의 생성 요청은 계정의 활성 무료 프로젝트 한도(2개)로 거절됐고 사용자가 클라우드 연결 보류를 선택했습니다. 기존 `terrarium` 프로젝트를 재사용하거나 변경하지 않았습니다.

## 연결할 대상

- 조직: Axpace (`umjypvqyvyduozodqkeh`)
- 프로젝트: Axpace
- 리전: Seoul / `ap-northeast-2`
- 초기 생성 도구 비용 안내: 월 $0. 재개 시 당시 요금과 한도를 다시 확인합니다.

## 준비된 경로

1. 한도 해소 후 새 프로젝트를 만들고 PostgreSQL 서버 연결 문자열·publishable key·server secret을 `.env`에 설정합니다. `AXPACE_MODE=supabase`, 서버 전용 `AXPACE_ENCRYPTION_KEY`도 필요합니다. 로컬 테스트 encryption.key를 유실하면 로컬에 보관한 제작자 키를 복호화할 수 없습니다.
2. `supabase/migrations/*_axpace_initial.sql`을 새 프로젝트에 적용합니다. 모든 앱 테이블은 RLS가 활성화되고 `anon`/`authenticated` Data API 접근은 허용하지 않습니다. FastAPI만 서버 DB 연결을 사용하며 매 요청의 사용자와 행 소유권을 확인합니다. 앱 데이터 접근을 클라이언트 Supabase SDK로 우회하지 않습니다.
3. Auth에서 공개 회원가입을 비활성화하고 초대 계정을 만듭니다. 각각의 Auth UUID와 이메일로 `profiles` 행을 추가합니다. cloud 모드의 `password_hash`는 NULL입니다. 권한 판단은 user_metadata를 사용하지 않습니다.
4. `axpace-private` Storage 버킷은 비공개입니다. FastAPI가 사용자 권한을 확인한 뒤 서버 키로 업로드·다운로드합니다. public URL은 발급하지 않습니다.
5. Supabase 모드에서는 HTTPS로 프런트와 API를 제공해야 refresh cookie가 전달됩니다. 개발용 HTTPS 리버스 프록시 또는 로컬 인증서를 설정합니다. 웹 origin은 `AXPACE_ORIGINS`에 정확히 지정합니다. secret과 DB 주소는 Vite 환경변수에 넣지 않습니다.
6. 보안 advisors 확인 후 계정 두 개로 로그인·주문·파일 접근 차단을 실제 프로젝트에서 검증합니다. SQL 마이그레이션은 준비됐지만 현재 클라우드 실행 결과는 없습니다.

로컬 테스트 계정·주문·파일은 자동 업로드하지 않습니다. 테스트 seed는 local 모드만 허용합니다. 클라우드 계정 provisioning은 프로젝트가 준비된 후 별도로 실행합니다.

## 데이터 접근 경계

공개 구성도 이 비공개 시제품에서는 로그인한 사용자에게만 표시됩니다. 실행 설정과 자격증명은 별도 테이블에 암호화해 저장합니다. 주문 스냅샷에는 판매 조건만 포함하고 실제 실행 설정은 암호화된 별도 필드에 보존합니다. 고객에게는 검수 전 납품물·원시 도구 인수·실행 지침을 반환하지 않습니다.
