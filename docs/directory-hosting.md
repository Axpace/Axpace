# 공식 중앙 디렉터리 운영 가이드

Axpace 클라이언트는 별도 설정이 없으면 기본 공식 디렉터리(`directory.DefaultURL`, 기본값 `https://directory.axpace.app`)에 연결합니다.
사용자는 언제든 `axpace directory off`(또는 `AXPACE_DIRECTORY=off`)로 끌 수 있으며, `axpace directory use <주소>`로 자체 디렉터리를 지정할 수 있습니다.

> 참고: 실제 공용 도메인(`directory.axpace.app`) DNS 및 서버 배포는 운영 계정의 인프라에서 아래 매니페스트로 수행해야 합니다.

---

## 1. 환경변수

| 변수 | 기본값 | 설명 |
|---|---|---|
| `AXPACE_DIRECTORY_URL` | (필수) | 디렉터리의 공개 HTTPS 주소 (JWT `aud` 검증에 사용) |
| `AXPACE_DIRECTORY_LISTEN` | `127.0.0.1:7790` (`PORT` 설정 시 `0.0.0.0:$PORT`) | 바인딩 주소 |
| `AXPACE_DIRECTORY_DB` | `~/.axpace/directory.db` | SQLite 파일 경로 (WAL 모드) |
| `AXPACE_DIRECTORY_SEARCH_RPM` | `120` | IP당 분당 검색 요청 한도 (`-1` 무제한) |
| `AXPACE_DIRECTORY_REGISTER_RPM` | `30` | IP당 분당 등록 요청 한도 (`-1` 무제한) |
| `AXPACE_DIRECTORY_ALLOW_HTTP` | `false` | 로컬 테스트용 `http://` 및 사설 IP 허용 (운영 금지) |
| `AXPACE_DIRECTORY_TRUST_PROXY` | `false` | 로컬/사설 리버스 프록시의 `X-Forwarded-For`/`X-Real-IP` 신뢰 |
| `AXPACE_DIRECTORY_CLIENT_IP_HEADER` | (비어 있음) | 프록시가 전달하는 실제 클라이언트 IP 헤더 이름 (예: `Fly-Client-IP`) |

---

## 2. 배포 방법

### A. Docker Compose + 리버스 프록시 (Caddy / nginx)

```sh
AXPACE_DIRECTORY_URL=https://directory.axpace.app docker compose up -d --build
```

Caddyfile 예시:
```caddy
directory.axpace.app {
    reverse_proxy 127.0.0.1:7790
}
```

### B. Fly.io

```sh
fly apps create axpace-directory
fly volumes create directory_data --app axpace-directory --region nrt --size 1
fly deploy . --config deploy/fly.toml --ha=false
fly certs add directory.axpace.app --app axpace-directory
```

### C. Linux systemd

```sh
sudo install -m 0755 ./axpace /usr/local/bin/axpace
sudo cp deploy/axpace-directory.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now axpace-directory
```

---

## 3. 자체 기본 도메인으로 CLI 빌드하기

```sh
go build -ldflags "-X github.com/axpace/axpace/internal/directory.DefaultURL=https://dir.my-org.com" ./cmd/axpace
```

---

## 4. 운영 모니터링 및 백업

- **헬스체크**: `GET /healthz` (SQLite ping 및 활성 허브/에이전트 수, `uptimeSeconds`)
- **통계**: `GET /v1/stats` (버전, 활성 허브·에이전트 수, 만료/갱신 주기)
- **자동 정리**: 24시간 미갱신 허브는 검색에서 제외되며, 7일(168시간) 이상 미갱신 항목은 `PruneLoop`가 매시간 자동 삭제합니다.
- **보안**: `AllowHTTP=false`일 때 `localhost`·루프백·사설/링크로컬 IP 등록(SSRF)을 차단합니다.
- **백업**: SQLite WAL 모드이므로 `sqlite3 /data/directory.db ".backup /backup/directory.db"`로 온라인 백업하세요.
