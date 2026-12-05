//! 로컬 환경 사실 수집과 AI CLI(claude / codex)를 이용한 환경 스캔.
//!
//! 설치된 프로그램과 버전은 앱이 직접 확인하고, AI 에이전트에게는 설정 파일을
//! 읽기만 허용한다. 결과 JSON 은 프론트엔드에서 다시 비밀값을 걸러낸다.

use serde::Serialize;
use serde_json::Value;
use std::collections::BTreeSet;
use std::env;
use std::io::Read;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::OnceLock;
use std::time::Duration;
use wait_timeout::ChildExt;

const SKILL: &str = include_str!("../../../skill/axpace-env-scan/SKILL.md");
const SCHEMA: &str = include_str!("../../../skill/axpace-env-scan/references/profile.schema.json");

const VERSION_TIMEOUT: Duration = Duration::from_secs(5);
const SCAN_TIMEOUT: Duration = Duration::from_secs(15 * 60);

/// `--version` 으로 확인할 프로그램. 이 목록 밖의 바이너리는 실행하지 않는다.
const PROBES: &[&str] = &[
    // AI 에이전트
    "claude", "codex", "gemini", "cursor-agent", "opencode", "aider", "amp", "goose", "herdr",
    // 런타임·언어
    "node", "python3", "uv", "bun", "deno", "go", "rustc", "java", "ruby", "swift",
    // 도구
    "git", "gh", "brew", "docker", "pnpm", "yarn", "npm",
    "wrangler", "vercel", "supabase", "aws", "gcloud", "flyctl",
    // 터미널·편집기
    "nvim", "code", "cursor", "zed",
];

/// /Applications 에서 이름으로 찾아볼 앱.
const APPS: &[&str] = &[
    "Ghostty", "Warp", "iTerm", "Alacritty", "kitty", "WezTerm", "cmux",
    "Visual Studio Code", "Cursor", "Zed", "Windsurf", "IntelliJ IDEA", "PyCharm", "WebStorm",
    "Xcode", "Android Studio", "Docker", "OrbStack", "Claude", "ChatGPT", "Codex",
];

/// 에이전트를 돌리는 개발 환경(ADE)과 멀티플렉서. 이름·바이너리·앱·설정 위치로 찾는다.
struct AdeSpec {
    name: &'static str,
    bins: &'static [&'static str],
    apps: &'static [&'static str],
    configs: &'static [&'static str],
    /// PATH 에 없을 때 앱 안에서 찾을 CLI (버전 확인용)
    app_bin: Option<&'static str>,
}

const ADES: &[AdeSpec] = &[
    AdeSpec { name: "Herdr", bins: &["herdr"], apps: &[], configs: &[".config/herdr"], app_bin: None },
    // stablyai/orca: Homebrew cask 기준 앱·CLI·설정 위치
    AdeSpec { name: "Orca", bins: &["orca"], apps: &["Orca"], configs: &[".orca", "Library/Application Support/Orca"], app_bin: Some("/Applications/Orca.app/Contents/Resources/bin/orca") },
    AdeSpec { name: "Conductor", bins: &[], apps: &["Conductor"], configs: &["Library/Application Support/com.conductor.app"], app_bin: None },
    AdeSpec { name: "cmux", bins: &["cmux"], apps: &["cmux"], configs: &[".config/cmux"], app_bin: None },
    AdeSpec { name: "Crystal", bins: &[], apps: &["Crystal"], configs: &[".crystal"], app_bin: None },
    AdeSpec { name: "Claude Squad", bins: &["claude-squad", "cs"], apps: &[], configs: &[".claude-squad"], app_bin: None },
    AdeSpec { name: "Vibe Kanban", bins: &["vibe-kanban"], apps: &[], configs: &[], app_bin: None },
    AdeSpec { name: "Sculptor", bins: &[], apps: &["Sculptor"], configs: &[], app_bin: None },
    AdeSpec { name: "Warp", bins: &[], apps: &["Warp"], configs: &[".warp"], app_bin: None },
    AdeSpec { name: "tmux", bins: &["tmux"], apps: &[], configs: &[".tmux.conf", ".config/tmux"], app_bin: None },
    AdeSpec { name: "zellij", bins: &["zellij"], apps: &[], configs: &[".config/zellij"], app_bin: None },
];

#[derive(Serialize, Clone)]
pub struct AdeCandidate {
    name: String,
    version: String,
    /// 찾은 근거: "bin", "app", "config"
    found_by: Vec<String>,
    /// 홈 기준 설정 위치 (~/...). 에이전트가 읽어 볼 곳.
    config_paths: Vec<String>,
}

#[derive(Serialize, Clone)]
pub struct Probe {
    name: String,
    version: String,
}

#[derive(Serialize, Clone)]
pub struct LocalFacts {
    os: String,
    arch: String,
    os_version: String,
    shell: String,
    terminal: String,
    binaries: Vec<Probe>,
    apps: Vec<String>,
    ade_candidates: Vec<AdeCandidate>,
}

#[derive(Serialize)]
pub struct AgentInfo {
    id: String,
    name: String,
    version: String,
}

pub(crate) fn home() -> PathBuf {
    dirs::home_dir().unwrap_or_else(|| PathBuf::from("/"))
}

/// GUI 앱은 로그인 셸의 PATH 를 물려받지 못하므로 직접 구성한다.
fn search_path() -> &'static Vec<PathBuf> {
    static CACHE: OnceLock<Vec<PathBuf>> = OnceLock::new();
    CACHE.get_or_init(|| {
        let mut dirs: Vec<PathBuf> = Vec::new();
        let shell = env::var("SHELL").unwrap_or_else(|_| "/bin/zsh".into());
        if let Ok(out) = run_capture(Command::new(&shell).args(["-l", "-c", "printf %s \"$PATH\""]), VERSION_TIMEOUT) {
            dirs.extend(env::split_paths(&out));
        }
        if let Some(p) = env::var_os("PATH") {
            dirs.extend(env::split_paths(&p));
        }
        let h = home();
        for extra in [
            ".local/bin", ".cargo/bin", ".bun/bin", ".npm-global/bin", ".volta/bin", ".deno/bin",
            ".local/share/mise/shims", ".asdf/shims",
        ] {
            dirs.push(h.join(extra));
        }
        for extra in ["/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"] {
            dirs.push(PathBuf::from(extra));
        }
        let mut seen = BTreeSet::new();
        dirs.retain(|d| seen.insert(d.clone()));
        dirs
    })
}

pub(crate) fn joined_path() -> std::ffi::OsString {
    env::join_paths(search_path()).unwrap_or_default()
}

pub(crate) fn which(bin: &str) -> Option<PathBuf> {
    search_path().iter().map(|d| d.join(bin)).find(|p| is_executable(p))
}

fn is_executable(p: &Path) -> bool {
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        p.metadata().map(|m| m.is_file() && m.permissions().mode() & 0o111 != 0).unwrap_or(false)
    }
    #[cfg(not(unix))]
    {
        p.is_file()
    }
}

/// 명령을 실행해 stdout 을 돌려준다. 시간 제한을 넘기면 종료시킨다.
pub(crate) fn run_capture(cmd: &mut Command, timeout: Duration) -> Result<String, String> {
    let mut child = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| e.to_string())?;
    let mut stdout = child.stdout.take().unwrap();
    let mut stderr = child.stderr.take().unwrap();
    let out_reader = std::thread::spawn(move || {
        let mut s = String::new();
        let _ = stdout.read_to_string(&mut s);
        s
    });
    let err_reader = std::thread::spawn(move || {
        let mut s = String::new();
        let _ = stderr.read_to_string(&mut s);
        s
    });
    let status = match child.wait_timeout(timeout).map_err(|e| e.to_string())? {
        Some(status) => status,
        None => {
            let _ = child.kill();
            let _ = child.wait();
            return Err(format!("시간 초과 ({}초)", timeout.as_secs()));
        }
    };
    let out = out_reader.join().unwrap_or_default();
    let err = err_reader.join().unwrap_or_default();
    if status.success() {
        Ok(out)
    } else {
        let msg = if err.trim().is_empty() { out } else { err };
        Err(msg.trim().chars().take(2000).collect())
    }
}

fn version_of(path: &Path) -> String {
    let mut cmd = Command::new(path);
    cmd.arg("--version").env("PATH", joined_path()).current_dir(home());
    run_capture(&mut cmd, VERSION_TIMEOUT)
        .ok()
        .and_then(|s| s.lines().find(|l| !l.trim().is_empty()).map(|l| l.trim().chars().take(80).collect()))
        .unwrap_or_default()
}

fn os_version() -> String {
    if cfg!(target_os = "macos") {
        run_capture(Command::new("/usr/bin/sw_vers").arg("-productVersion"), VERSION_TIMEOUT)
            .map(|s| s.trim().to_string())
            .unwrap_or_default()
    } else {
        String::new()
    }
}

fn collect_facts() -> LocalFacts {
    let handles: Vec<_> = PROBES
        .iter()
        .filter_map(|name| which(name).map(|p| (name.to_string(), p)))
        .map(|(name, p)| std::thread::spawn(move || Probe { version: version_of(&p), name }))
        .collect();
    let binaries = handles.into_iter().filter_map(|h| h.join().ok()).collect();

    let mut apps = Vec::new();
    for dir in [PathBuf::from("/Applications"), home().join("Applications")] {
        if let Ok(entries) = std::fs::read_dir(&dir) {
            for e in entries.flatten() {
                let name = e.file_name().to_string_lossy().trim_end_matches(".app").to_string();
                if APPS.iter().any(|a| name.starts_with(a)) && !apps.contains(&name) {
                    apps.push(name);
                }
            }
        }
    }
    apps.sort();

    let h = home();
    let app_exists = |name: &str| {
        [PathBuf::from("/Applications"), h.join("Applications")]
            .iter()
            .any(|d| d.join(format!("{name}.app")).exists())
    };
    let ade_candidates = ADES
        .iter()
        .filter_map(|spec| {
            let mut found_by = Vec::new();
            let bin = spec
                .bins
                .iter()
                .find_map(|b| which(b))
                .or_else(|| spec.app_bin.map(PathBuf::from).filter(|p| is_executable(p)));
            if bin.is_some() {
                found_by.push("bin".to_string());
            }
            if spec.apps.iter().any(|a| app_exists(a)) {
                found_by.push("app".to_string());
            }
            let config_paths: Vec<String> = spec
                .configs
                .iter()
                .filter(|c| h.join(c).exists())
                .map(|c| format!("~/{c}"))
                .collect();
            if !config_paths.is_empty() {
                found_by.push("config".to_string());
            }
            if found_by.is_empty() {
                return None;
            }
            Some(AdeCandidate {
                name: spec.name.to_string(),
                version: bin.map(|p| version_of(&p)).unwrap_or_default(),
                found_by,
                config_paths,
            })
        })
        .collect();

    LocalFacts {
        os: env::consts::OS.into(),
        arch: env::consts::ARCH.into(),
        os_version: os_version(),
        shell: env::var("SHELL").unwrap_or_default().rsplit('/').next().unwrap_or_default().into(),
        terminal: env::var("TERM_PROGRAM").unwrap_or_default(),
        binaries,
        apps,
        ade_candidates,
    }
}

#[tauri::command]
pub async fn local_facts() -> Result<LocalFacts, String> {
    tauri::async_runtime::spawn_blocking(collect_facts).await.map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn detect_agents() -> Result<Vec<AgentInfo>, String> {
    tauri::async_runtime::spawn_blocking(|| {
        [("claude", "Claude Code"), ("codex", "Codex")]
            .into_iter()
            .filter_map(|(id, name)| {
                which(id).map(|p| AgentInfo { id: id.into(), name: name.into(), version: version_of(&p) })
            })
            .collect()
    })
    .await
    .map_err(|e| e.to_string())
}

fn prompt(facts: &LocalFacts) -> String {
    let facts_json = serde_json::to_string_pretty(facts).unwrap_or_default();
    format!(
        "아래 스킬 지침을 따라 이 컴퓨터의 AI 작업환경을 읽고 프로필 JSON 하나만 출력하라.\n\
         설치 프로그램·버전은 앱이 이미 확인한 아래 사실을 그대로 쓰고, 설정 파일은 직접 읽어 보완하라.\n\
         명령 실행이 막혀 있으면 파일 읽기(Read/Glob/Grep)만으로 진행하라.\n\n\
         <local_facts>\n{facts_json}\n</local_facts>\n\n<skill>\n{SKILL}\n</skill>"
    )
}

/// OpenAI 구조화 출력이 받지 않는 키워드를 제거한 스키마.
fn codex_schema() -> Value {
    fn strip(v: &mut Value) {
        match v {
            Value::Object(map) => {
                for k in ["$schema", "title", "maxLength", "maxItems"] {
                    map.remove(k);
                }
                map.values_mut().for_each(strip);
            }
            Value::Array(items) => items.iter_mut().for_each(strip),
            _ => {}
        }
    }
    let mut v: Value = serde_json::from_str(SCHEMA).expect("schema is valid JSON");
    strip(&mut v);
    v
}

/// 마지막 응답 텍스트에서 JSON 객체를 꺼낸다.
pub(crate) fn extract_object(text: &str) -> Result<Value, String> {
    let t = text.trim();
    if let Ok(v @ Value::Object(_)) = serde_json::from_str::<Value>(t) {
        return Ok(v);
    }
    let (start, end) = (t.find('{'), t.rfind('}'));
    match (start, end) {
        (Some(s), Some(e)) if e > s => serde_json::from_str(&t[s..=e]).map_err(|e| format!("JSON 해석 실패: {e}")),
        _ => Err("에이전트 응답에서 JSON을 찾지 못했습니다.".into()),
    }
}

const DENY_READ: &[&str] = &[
    "Read(~/.ssh/**)", "Read(~/.aws/**)", "Read(~/.gnupg/**)", "Read(~/.config/gcloud/**)",
    "Read(~/Library/Keychains/**)", "Read(~/Library/Application Support/Google/**)",
    "Read(~/Library/Cookies/**)", "Read(**/.env)", "Read(**/.env.*)", "Read(**/*.pem)",
    "Read(**/*.key)", "Read(~/.netrc)", "Read(~/.zsh_history)", "Read(~/.bash_history)",
    // ADE 세션·로그: 프로젝트 경로와 대화가 들어 있다.
    "Read(~/.config/herdr/session*)", "Read(~/.config/herdr/session-snapshots/**)", "Read(~/.config/herdr/*.log)",
    "Read(**/session-snapshots/**)", "Read(~/.claude/projects/**)", "Read(~/.codex/sessions/**)",
];

fn scan_with_claude(facts: &LocalFacts) -> Result<Value, String> {
    let bin = which("claude").ok_or("claude CLI를 찾지 못했습니다.")?;
    let mut cmd = Command::new(bin);
    cmd.current_dir(home())
        .env("PATH", joined_path())
        .arg("-p")
        .arg(prompt(facts))
        .args(["--output-format", "json", "--no-session-persistence"])
        .args(["--json-schema", SCHEMA])
        .args(["--tools", "Read,Glob,Grep"])
        .args(["--allowedTools", "Read", "Glob", "Grep"])
        .arg("--disallowedTools")
        .args(DENY_READ);
    let out = run_capture(&mut cmd, SCAN_TIMEOUT)?;
    let envelope: Value = serde_json::from_str(out.trim()).map_err(|e| format!("claude 출력 해석 실패: {e}"))?;
    if envelope.get("is_error").and_then(Value::as_bool) == Some(true) {
        return Err(envelope.get("result").and_then(Value::as_str).unwrap_or("claude 실행 실패").into());
    }
    if let Some(v @ Value::Object(_)) = envelope.get("structured_output") {
        return Ok(v.clone());
    }
    extract_object(envelope.get("result").and_then(Value::as_str).unwrap_or_default())
}

fn scan_with_codex(facts: &LocalFacts) -> Result<Value, String> {
    let bin = which("codex").ok_or("codex CLI를 찾지 못했습니다.")?;
    let dir = tempfile::tempdir().map_err(|e| e.to_string())?;
    let schema_path = dir.path().join("schema.json");
    let out_path = dir.path().join("last.txt");
    std::fs::write(&schema_path, codex_schema().to_string()).map_err(|e| e.to_string())?;
    let mut cmd = Command::new(bin);
    cmd.current_dir(home())
        .env("PATH", joined_path())
        .args(["exec", "--sandbox", "read-only", "--skip-git-repo-check", "--ephemeral"])
        .arg("--cd")
        .arg(home())
        .arg("--output-schema")
        .arg(&schema_path)
        .arg("--output-last-message")
        .arg(&out_path)
        .arg(prompt(facts));
    run_capture(&mut cmd, SCAN_TIMEOUT)?;
    let text = std::fs::read_to_string(&out_path).map_err(|e| format!("codex 결과를 읽지 못했습니다: {e}"))?;
    extract_object(&text)
}

#[tauri::command]
pub async fn run_scan(agent: String) -> Result<Value, String> {
    tauri::async_runtime::spawn_blocking(move || {
        let facts = collect_facts();
        let mut profile = match agent.as_str() {
            "claude" => scan_with_claude(&facts)?,
            "codex" => scan_with_codex(&facts)?,
            other => return Err(format!("지원하지 않는 에이전트: {other}")),
        };
        // 홈 경로를 ~ 로 바꿔 사용자 이름이 새지 않게 한다.
        let home = home().to_string_lossy().to_string();
        if home.len() > 1 {
            let s = profile.to_string().replace(&home, "~");
            profile = serde_json::from_str(&s).map_err(|e| e.to_string())?;
        }
        Ok(profile)
    })
    .await
    .map_err(|e| e.to_string())?
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn schema_is_valid_and_codex_variant_strips_limits() {
        let s = codex_schema().to_string();
        assert!(!s.contains("maxLength") && !s.contains("maxItems"));
        assert!(s.contains("\"additionalProperties\":false"));
    }

    #[test]
    fn finds_ade_candidates_without_panicking() {
        let facts = collect_facts();
        for a in &facts.ade_candidates {
            assert!(!a.found_by.is_empty());
            assert!(a.config_paths.iter().all(|p| p.starts_with("~/")));
        }
    }

    #[test]
    fn extracts_object_from_wrapped_text() {
        let v = extract_object("결과입니다\n```json\n{\"a\":1}\n```").unwrap();
        assert_eq!(v["a"], 1);
        assert!(extract_object("no json").is_err());
    }
}

#[cfg(test)]
mod live {
    use super::*;

    /// 이 컴퓨터에서 찾은 ADE 후보를 출력한다. `cargo test print_ade -- --ignored --nocapture`
    #[test]
    #[ignore]
    fn print_ade() {
        println!("{}", serde_json::to_string_pretty(&collect_facts().ade_candidates).unwrap());
    }

    /// 실제 claude CLI 로 스캔한다. `cargo test live_claude_scan -- --ignored --nocapture`
    #[test]
    #[ignore]
    fn live_claude_scan() {
        let facts = collect_facts();
        let v = scan_with_claude(&facts).expect("scan");
        println!("{}", serde_json::to_string_pretty(&v).unwrap());
    }
}
