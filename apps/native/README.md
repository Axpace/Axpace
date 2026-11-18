# Axpace Tauri 앱

웹과 같은 서비스 화면에 기기 전용 기능을 추가하는 Tauri 앱입니다. **iOS는 이 프로젝트에 포함하지 않으며 나중에 `apps/ios/`에서 Swift로 개발합니다.**

랜딩·로그인·회원가입·비밀번호·탐색·작업환경·상품·주문·외부 연결은 `frontend/src`의 동일한 화면과 API 로직을 사용합니다. 데스크톱에는 **로컬 Codex**, Android에는 **PC 연결** 탭만 추가합니다. 로컬 탭에는 기존 설치 명령 복사·설치 확인·연결·대화·도구 상태·승인/거부·취소·연결 종료를 옮겼습니다. Android의 PC 연결은 안내 화면이며 원격 제어는 구현 전입니다. OS 보안 저장소·주문 자동 실행·원격 승인·푸시·서명 배포는 후속 단계입니다.

## 지원 목표

| 플랫폼 | 첫 베타 대상 | 이 단계의 검증 |
| --- | --- | --- |
| macOS | 13+, Apple Silicon·Intel | Apple Silicon에서 앱 빌드·실행, Codex 세션 연결, 승인 거부·취소 화면 검증 |
| Windows | 11, x64 | CI 구성, 실제 실행은 아직 미검증 |
| Linux | Ubuntu 24.04, x64 | CI 구성, 실제 실행은 아직 미검증 |
| Android | 10+ (API 29), 휴대폰 우선 | ARM64 디버그 APK 빌드·서명 검사 통과, 기기 실행은 미검증 |

지원 목표는 검증 완료 목록이 아닙니다. 최소 OS·설치·서명·업데이트 검증 후 출시합니다.

## 실행

1. Node.js 22.18+, Rust 1.90+와 [Tauri 플랫폼별 준비 도구](https://v2.tauri.app/start/prerequisites/)를 설치합니다. macOS에는 Xcode, Windows에는 C++ 빌드 도구와 WebView2, Linux에는 WebKitGTK 4.1 개발 패키지가 필요합니다.
2. 저장소 루트에서 아래를 실행합니다.

```sh
npm ci --prefix frontend
cd apps/native
npm ci
npm run tauri -- dev
```

mise가 Rust를 관리하지만 기본 버전을 설정하지 않았다면 `mise exec rust@stable -- npm run tauri -- dev`로 실행할 수 있습니다. OS 전역 기본 도구 설정을 변경할 필요는 없습니다.

3. 웹과 같은 Axpace 계정으로 로그인한 뒤 사이드바의 **로컬 Codex**에서 **설치 확인**을 누르고 작업 폴더의 전체 경로를 입력한 뒤 **Codex 연결**을 누릅니다. 기존 Codex 로그인 상태가 없으면 앱에 나타나는 ChatGPT 로그인 버튼을 사용합니다. 이 로그인은 Codex용이며 Axpace 웹 계정 로그인과 별개입니다.

개발 어댑터는 npm 잠금 파일에 고정한 `@agentclientprotocol/codex-acp` 2.2.2입니다. 기본 모드는 읽기 전용이며 변경이 필요하면 에이전트가 제공하는 실행 권한을 직접 선택합니다. 임의 명령 문자열을 셸로 합치지 않고 실행 파일과 인자 배열을 분리합니다. 작업 폴더가 실행 격리를 제공하는 것은 아닙니다.

## 간단한 Codex 설치 안내

Node.js·npm이 있는 PC에서는 앱의 **설치 명령 복사**를 눌러 터미널에 붙여넣고 실행합니다.

```sh
npm install -g @agentclientprotocol/codex-acp@2.2.2
```

호환되는 Codex가 함께 설치됩니다. 설치 후 **설치 확인**을 누르면 Node와 ACP 패키지 경로를 다시 찾습니다. 설치 명령을 앱에서 자동 실행하거나 별도 다운로드·업데이트 관리자를 만들지는 않습니다.

PATH와 일반적인 npm 전역 설치 위치를 확인합니다. Windows에서는 npm의 `.cmd`를 실행하지 않고 Node로 어댑터 스크립트를 직접 실행합니다. 디버그 앱은 전역 설치가 없으면 프로젝트의 개발용 패키지를 사용하며 화면에 `(개발용)`을 표시합니다. Node를 새로 설치했다면 앱을 다시 여세요. 사용자 지정 npm prefix나 버전 관리자 경로가 앱에 전달되지 않으면 **직접 설정**에서 실행 파일·인자를 지정할 수 있습니다. 설치 확인은 파일 경로 확인이며 실제 실행 가능 여부는 연결 시 검증합니다. 설치 파일 내용을 읽거나 버전을 따로 조회하지 않습니다.

## 구조

```text
../../frontend/src/         공통 화면·라우트·인증·업무 API·스타일
src/App.tsx                 공통 앱과 기기 전용 탭 조합
src/LocalAgent.tsx          로컬 연결·대화·권한 승인 화면
src/client.ts              네이티브 API 요청·저장 대화상자·외부 링크
src/shared-ui.test.ts       공통 메뉴와 앱 전용 탭 구분 검사
src/session.ts              ACP 이벤트를 화면 상태로 변환
src/session.test.ts         취소 상태와 출력 크기 제한 검사
src-tauri/src/lib.rs        앱 진입점, 제한된 IPC, 종료 처리
src-tauri/src/cloud.rs      고정된 운영 API 통신·메모리 쿠키·경계 검사
src-tauri/src/acp.rs        ACP v1 기능 협상·인증·세션·승인·취소
src-tauri/src/process.rs    실행 경로 검증·환경변수 제한·프로세스 그룹
src-tauri/src/setup.rs      Node·npm 전역 설치 탐색과 설치 상태 테스트
src-tauri/src/acp_tests.rs  실제 stdio 자식 프로세스 통합 테스트
src-tauri/tests/fixtures/   비용 없는 테스트용 ACP 에이전트
src-tauri/capabilities/     데스크톱과 모바일 권한 분리
src-tauri/gen/android/      Android 플랫폼 소스와 Gradle 빌드 설정
```

공통 화면과 웹 진입점은 `../../frontend/`, 클라우드 API는 `../../backend/`, 배포는 `../../deploy/cloudflare/`에 있습니다. 앱은 공통 화면을 로컬 번들로 빌드하며 외부 웹사이트에 실행 권한을 부여하지 않습니다. 웹은 BrowserRouter, 앱은 MemoryRouter를 사용합니다. 로컬 Codex 탭은 첫 방문부터 유지해 다른 탭으로 이동해도 대화·입력이 사라지지 않고, 로그아웃하면 연결을 종료합니다.

`frontend/src/client.ts`를 통해 통신·파일 저장·다운로드 링크만 교체합니다. Rust 통신은 HTTPS 운영 호스트의 `/api/v1` 경로만 허용하고 리다이렉트·임의 헤더·과도한 본문을 차단합니다. HttpOnly refresh 쿠키는 Rust 메모리에만, access token은 공통 API 모듈 메모리에만 둡니다. **앱을 종료하면 다시 로그인해야 합니다.** 브라우저 쿠키를 공유하지 않으며, 메일 인증은 웹에서 완료한 뒤 앱에서 로그인합니다. OS 보안 저장소와 인증 링크의 앱 복귀는 아직 구현하지 않았습니다.

파일 업로드는 공통 폼을 사용하고 직접 파일 다운로드는 사용자가 고른 저장 위치만 허용합니다. 서버가 반환한 HTTPS 다운로드 링크는 시스템 브라우저로 엽니다. CSP는 공통 글꼴과 IPC만 허용하고 API 요청은 제한된 Rust 명령으로 처리합니다. Android HTTPS 검증에는 번들 CA 인증서를 사용합니다.

ACP 프로토콜은 [공식 Rust SDK](https://github.com/agentclientprotocol/rust-sdk) 3.3.0을 사용합니다. Codex는 [ACP 어댑터](https://github.com/agentclientprotocol/codex-acp)로 연결합니다. 두 패키지의 라이선스는 Apache-2.0이며, 실제 배포 시 포함하는 Codex·Node 등의 고지와 배포 조건도 함께 확인해야 합니다. 실험 단계의 ACP v2는 활성화하지 않습니다.

## 검증

```sh
npm --prefix ../../frontend run build
npm --prefix ../../frontend test
npm run build
npm test
cargo test --manifest-path src-tauri/Cargo.toml --lib
cargo clippy --manifest-path src-tauri/Cargo.toml -- -D warnings
```

테스트는 가짜 ACP 에이전트를 실제 자식 프로세스로 실행해 스트리밍, 대량 stderr, 잘못된 승인 선택, 거부, 취소 후 오래된 승인 차단, 충돌, 연결 종료, Unix 프로세스 그룹 정리를 검사합니다. `AXPACE_TEST_SECRET=test-canary`를 설정하면 이 값이 자식에게 전달되지 않는지도 검사합니다. 사용자 파일·계정·모델 호출은 사용하지 않습니다.

설치 탐색 테스트는 Unix·Windows의 npm 폴더 구조, 설치 제거 후 재확인, Node 누락, 개발용 패키지 구분과 잘못된 위치·파일이 아닌 경로를 검사합니다. 경로 확인은 별도 작업에서 처리해 화면을 막지 않습니다.

실제 Codex 어댑터의 초기화·세션 생성만 확인하는 별도 검사입니다. 이미 Codex에 로그인되어 있어야 하며 모델 프롬프트는 보내지 않습니다.

```sh
cargo test --manifest-path src-tauri/Cargo.toml --lib real_codex_initializes_and_creates_a_session -- --ignored
```

2026-10-10 설치 안내 변경 후 자동 테스트 8개와 터미널의 실제 Codex 초기화·세션 생성 검사를 통과했습니다. 새 macOS 앱에서도 설치 탐색·재확인·명령 복사를 확인했습니다. 다만 새 번들에서의 실제 연결은 개발용 어댑터의 파일 읽기 대기 후 30초 초기화 제한에 걸렸습니다. 터미널 검사가 통과해도 이 앱 실행 경로의 검증은 완료로 보지 않습니다. OS 파일 접근 환경을 추가 확인해야 하며 권한 설정은 변경하지 않았습니다.

2026-10-11 공통 화면 통합 후 웹 7개·앱 3개·Rust 9개 테스트와 Clippy, 웹 빌드, macOS 번들 및 Android ARM64 APK 빌드가 통과했습니다. 별도의 읽기 전용 운영 `/health` 검사도 통과했습니다. 실제 macOS 앱에서 랜딩·로그인·비밀번호 화면 전환을 확인했고, 테스트 계정 표시용 fixture에서 공통 주문 탭 전환과 로컬 입력 보존을 확인했습니다. 이 fixture는 실제 계정이나 운영 데이터를 사용하지 않습니다. 실제 계정 로그인부터 파일 업로드·저장까지의 통합 검증과 각 플랫폼 실기기 검증은 남아 있습니다. 기존 macOS Codex 파일 접근 시간 초과 문제는 이번 화면 통합으로 해결되었다고 보지 않습니다.

데스크톱 CI는 `../../.github/workflows/native.yml`에 있습니다. 공통 화면의 의존성을 위해 frontend 패키지도 설치합니다. 클라우드 배포나 앱 공개 릴리스를 수행하지 않습니다.

## Android

[Tauri Android 준비 사항](https://v2.tauri.app/start/prerequisites/#android)에 따라 Android Studio, SDK, Command-line Tools, NDK, JDK와 Rust Android 타깃을 준비합니다. 현재 개발 PC에는 사용자 동의를 받은 SDK 약관으로 Command-line Tools 23.0과 NDK 30.0.16248370을 설치했습니다. 플랫폼 프로젝트는 이미 생성되어 있어 다시 초기화할 필요가 없습니다. `JAVA_HOME`, `ANDROID_HOME`, `NDK_HOME`은 각 개발 PC의 경로를 사용합니다.

```sh
# macOS의 Android Studio 기본 설치 위치 기준
export JAVA_HOME='/Applications/Android Studio.app/Contents/jbr/Contents/Home'
export ANDROID_HOME="$HOME/Library/Android/sdk"
export NDK_HOME="$ANDROID_HOME/ndk/30.0.16248370"
rustup target add aarch64-linux-android
npm run tauri -- android build --debug --target aarch64 --apk --ci

# Android 기기 또는 에뮬레이터 연결 후 개발 실행
npm run tauri -- android dev
```

Rust를 mise로 관리한다면 위 `rustup`과 `npm` 명령 앞에 `mise exec rust@stable --`를 붙입니다. 현재 ARM64 타깃을 준비했으며, 다른 CPU로 빌드할 때는 해당 Rust 타깃을 추가합니다.

디버그 APK는 `src-tauri/gen/android/app/build/outputs/apk/universal/debug/app-universal-debug.apk`에 생성됩니다. 이름에 `universal`이 있어도 위 명령으로 만든 파일은 ARM64 전용입니다. 앱 ID는 `app.axpace.client.debug`, 최소 API는 29이며 디버그 서명으로 검증했습니다. 스토어 배포용 빌드는 아닙니다. 현재 연결된 Android 기기가 없어 실제 설치·실행은 확인하지 못했습니다.

현재 Tauri 템플릿은 AGP 9.3.1과 Gradle 9.6.1에 고정되어 있습니다. 빌드는 통과했지만 AGP 10에서 제거될 API 관련 경고가 있어, Android 빌드 도구를 올릴 때 Tauri 템플릿 호환성을 함께 확인해야 합니다.

네이티브 모바일 빌드에서는 ACP 프로세스 코드와 실행 IPC를 포함하지 않습니다. 플랫폼 프로젝트의 소스·Gradle 설정은 추적하고 `local.properties`, 빌드 캐시, 서명 키는 Git에서 제외합니다.

## 데이터와 알려진 제한

- 계정 세션은 앱 실행 중에 갱신하고 로그아웃 시 Rust 쿠키도 지웁니다. 앱 재시작 후 세션 복원은 미구현입니다.
- 대화와 승인은 메모리에만 보관합니다. 창을 새로 고치거나 앱을 재시작하면 복원되지 않으며 클라우드로 업로드하지 않습니다.
- 파일/터미널 ACP 기능은 광고하지 않습니다. Codex 자체 도구는 선택한 실행 모드와 Codex 설정의 권한을 사용합니다.
- 승인 요청은 5분 후 취소하며, 중단 확인이 15초를 넘으면 연결을 종료합니다. 이미 수행된 파일 변경을 되돌리지는 않습니다.
- 실행 환경은 OS 경로와 Codex 로그인 경로만 전달합니다. `OPENAI_API_KEY`·서버 키 등의 환경변수를 자동 상속하지 않습니다. 원시 stderr는 저장하거나 UI·클라우드로 전달하지 않고 비워서 파이프 정지를 방지합니다.
- 지금은 창 닫기가 앱 종료이며 실행 중인 에이전트도 정리합니다. 트레이 유지·백그라운드 주문 수신은 구현 전입니다. 대화 완료가 Axpace 납품 완료를 의미하지 않습니다.

전체 할 일은 [개발 계획 페이지](https://chatgpt.com/space/page_175584ad662c8191b55cc81f82ba1d4b)에서 관리합니다. 웹·데스크톱·모바일의 구현 범위는 [화면 및 기능 현황](https://chatgpt.com/space/page_274650e391e88191987e9800ff5289fe)에 정리했습니다.
