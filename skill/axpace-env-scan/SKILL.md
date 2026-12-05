---
name: axpace-env-scan
description: Read this computer's AI working environment (coding agents, their skills and MCP servers, the ADE they run in such as Herdr or Orca, terminal, editors, languages, CLI tools, workflow habits) and output an Axpace environment profile JSON for a shareable environment card. Use when the user asks to scan, describe or share their AI/dev setup, or "make my Axpace card".
---

# Axpace 작업환경 스캔

이 컴퓨터에서 AI로 일하는 환경을 **읽기만** 해서 `references/profile.schema.json` 형식의 JSON 하나를 만든다. 결과는 다른 사람에게 공유되는 카드가 되므로, 무엇을 쓰는지만 적고 비밀은 절대 담지 않는다.

## 규칙

- **읽기 전용.** 파일을 만들거나 고치거나 지우지 않는다. 설치·네트워크 요청·로그인도 하지 않는다.
- **비밀값 금지.** API 키, 토큰, 비밀번호, 쿠키, `env` 블록의 값, 개인 이메일, 접속 URL의 자격 증명은 읽더라도 출력에 넣지 않는다. MCP 서버는 이름과 용도만 적는다.
- **개인 경로 금지.** 홈 경로는 `~`로 쓰고, 회사·고객·저장소 이름처럼 사적인 프로젝트 이름은 적지 않는다.
- **확인한 것만.** 실제로 찾은 것만 적는다. 모르는 문자열 필드는 `""`, 없는 목록은 `[]`.
- `.env`, `*.pem`, `id_*`, 키체인, 브라우저 프로필, 셸 히스토리, ADE의 세션·로그·스냅샷 파일은 열지 않는다.

## 살펴볼 곳

필요한 만큼만 본다. 명령은 `which`, `--version`, `ls`, `uname`, `sw_vers` 정도로 충분하다.

1. **OS·셸·터미널:** `uname -sm`, `sw_vers`(macOS), `$SHELL`, `$TERM_PROGRAM`, `~/.zshrc`의 플러그인/프롬프트 줄 (`starship`, `oh-my-zsh` 등).
2. **AI 에이전트:** `claude`, `codex`, `gemini`, `cursor-agent`, `opencode`, `aider`, `amp`, `goose` 등의 설치 여부와 버전.
   - Claude Code: `~/.claude/settings.json`(모델, 훅 유무, 플러그인), `~/.claude/skills/`, `~/.claude/plugins/`, `~/.claude/CLAUDE.md`(작업 방식 힌트), `~/.claude.json`의 `mcpServers` 키 이름.
   - Codex: `~/.codex/config.toml`(모델, `[mcp_servers.*]` 이름), `~/.codex/AGENTS.md`, `~/.codex/skills/`.
   - 기타 에이전트도 같은 방식으로 설정 폴더의 스킬·MCP 이름만 확인.
   - 가장 설정이 많이 되어 있거나 최근 쓴 흔적이 큰 것을 `primary: true`로.
3. **스킬:** 각 스킬 폴더의 `SKILL.md` 앞부분(frontmatter)에서 `name`과 `description` 첫 문장만.
4. **ADE (중요):** 에이전트를 돌리고 관리하는 환경. 앱이 `local_facts.ade_candidates`로 후보와 설정 위치를 준다. 후보마다 확인하고, 없으면 아래를 직접 찾는다.
   - 예: Herdr(`~/.config/herdr`), Orca, Conductor, cmux, Crystal, Claude Squad(`~/.claude-squad`), Vibe Kanban, Sculptor, Warp, tmux(`~/.tmux.conf`), zellij(`~/.config/zellij`).
   - **연동 확인:** 에이전트 설정에서 이 ADE를 부르는 곳을 찾는다. Claude Code `~/.claude/settings.json`의 `hooks`, Codex `~/.codex/config.toml`의 훅·`notify`, 스킬·플러그인 이름에 ADE 이름이 들어간 것. 거기서 어떤 에이전트를 이 환경에서 돌리는지(`agents`)와 쓰는 기능(`features`)을 적는다.
   - **설정 파일:** 레이아웃·패널·세션 동작·키바인딩처럼 작업 방식이 드러나는 것만 본다. 테마·색은 적지 않는다.
   - **세션 파일은 열지 않는다.** `session.json`, 스냅샷, 로그, 소켓에는 프로젝트 경로와 대화가 들어 있다.
   - 에이전트 대부분을 여기서 돌리면 `primary: true`.
   - Ghostty, iTerm, Alacritty, kitty, WezTerm 같은 **일반 터미널은 ADE가 아니다.** `terminal`에 적는다.
5. **에디터:** VS Code, Cursor, Zed, JetBrains, Neovim 등.
6. **언어·도구:** `node`, `python3`, `uv`, `bun`, `go`, `rustc`, `java`, `docker`, `gh`, `git`, `brew`, 클라우드 CLI (`wrangler`, `vercel`, `supabase`, `aws`, `gcloud`) 버전.
7. **작업 방식:** 위 설정에서 드러나는 습관만 짧게 (예: "훅으로 커밋 전 테스트", "작업마다 git worktree", "한국어로 지시").

## 출력

마지막 응답은 스키마에 맞는 JSON 객체 **하나만** 낸다. 설명 문장이나 코드펜스를 붙이지 않는다.

- `title`: 이 환경의 특징이 드러나는 한 줄 (80자 이내).
- `summary`: 어떻게 일하는지 2~3문장 (280자 이내).
- `tags`: 검색용 키워드 최대 12개 (예: `claude-code`, `typescript`, `tauri`).
- 문장은 사용자의 언어(기본 한국어)로 쓴다.

Axpace 앱은 이 JSON을 받아 비밀값을 한 번 더 걸러내고, 사용자가 확인·수정한 뒤에만 카드로 올린다.
