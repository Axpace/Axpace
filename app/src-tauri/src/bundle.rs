//! 공유 번들 수집: 받는 사람의 에이전트가 환경을 재현하는 데 필요한 파일과 설정.
//!
//! 앱이 정해진 위치에서만 읽는다. AI 는 관여하지 않는다.
//! - 스킬 파일: 보내는 사람이 고른 스킬 폴더 (출처가 없는 스킬)
//! - MCP: `~/.codex/config.toml` 의 `[mcp_servers.*]`, `~/.claude.json` 의 `mcpServers`
//!   → 명령·인자·URL 만, 환경변수와 헤더는 이름만
//! - ADE 설정: Herdr 등 설정 폴더의 설정 파일 (세션·로그·스냅샷 제외)
//! - 훅: Claude `settings.json` 의 `hooks`, Codex `hooks.json`, 그리고 훅이 부르는 홈 안의 스크립트

use crate::scan::home;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::fs;
use std::path::{Path, PathBuf};

const SKILL_ROOTS: &[&str] = &[".agents/skills", ".claude/skills", ".codex/skills"];
const MAX_FILE: u64 = 256 * 1024;
const MAX_SKILL: u64 = 2 * 1024 * 1024;
const MAX_TOTAL: u64 = 6 * 1024 * 1024;
const MAX_CONFIG: u64 = 64 * 1024;

#[derive(Serialize, Deserialize, Clone, Debug)]
pub struct BundleFile {
    /// 번들 안 경로: skills/<name>/..., ade/<name>/..., hooks/<agent>/...
    pub path: String,
    pub content: String,
}

#[derive(Serialize, Clone, Debug)]
pub struct Skipped {
    pub path: String,
    pub reason: String,
}

#[derive(Serialize, Clone, Debug, PartialEq)]
pub struct McpServer {
    pub name: String,
    pub agent: String,
    /// "stdio" | "http"
    pub transport: String,
    pub command: String,
    pub args: Vec<String>,
    pub url: String,
    /// 받는 사람이 채울 환경변수·헤더 이름 (값은 담지 않는다)
    pub env_keys: Vec<String>,
    pub header_keys: Vec<String>,
}

#[derive(Serialize, Clone, Debug)]
pub struct HookSet {
    pub agent: String,
    /// 원본 훅 정의 (JSON). 명령 안의 홈 경로는 ~ 로 바꾼다.
    pub definition: Value,
}

#[derive(Serialize, Clone, Debug, Default)]
pub struct Bundle {
    pub files: Vec<BundleFile>,
    pub skipped: Vec<Skipped>,
    pub mcp: Vec<McpServer>,
    pub hooks: Vec<HookSet>,
    pub size: u64,
}

fn tilde(home: &Path, s: &str) -> String {
    let h = home.to_string_lossy();
    if h.len() > 1 { s.replace(h.as_ref(), "~") } else { s.to_string() }
}

/// 텍스트 파일만 읽는다 (NUL 이 있거나 UTF-8 이 아니면 바이너리).
fn read_text(p: &Path, max: u64) -> Result<String, String> {
    let meta = fs::metadata(p).map_err(|e| e.to_string())?;
    if meta.len() > max {
        return Err(format!("{}KB 초과", max / 1024));
    }
    let bytes = fs::read(p).map_err(|e| e.to_string())?;
    if bytes.contains(&0) {
        return Err("바이너리".into());
    }
    String::from_utf8(bytes).map_err(|_| "텍스트가 아님".into())
}

fn walk(dir: &Path, base: &Path, out: &mut Vec<PathBuf>) {
    let Ok(entries) = fs::read_dir(dir) else { return };
    let mut entries: Vec<_> = entries.flatten().collect();
    entries.sort_by_key(|e| e.file_name());
    for e in entries {
        let name = e.file_name().to_string_lossy().to_string();
        if name.starts_with('.') || ["node_modules", "target", "dist", "__pycache__"].contains(&name.as_str()) {
            continue;
        }
        let p = e.path();
        // 폴더 안의 심볼릭 링크는 따라가지 않는다 (밖으로 나가는 파일 방지).
        let Ok(ft) = e.file_type() else { continue };
        if ft.is_symlink() {
            continue;
        }
        if ft.is_dir() {
            walk(&p, base, out);
        } else if ft.is_file() {
            out.push(p);
        }
    }
}

fn skill_dir(home: &Path, name: &str) -> Option<PathBuf> {
    if name.is_empty() || name.contains('/') || name.contains("..") || name.starts_with('.') {
        return None;
    }
    SKILL_ROOTS.iter().map(|r| home.join(r).join(name)).find(|p| p.join("SKILL.md").is_file())
}

fn add_skill(home: &Path, name: &str, b: &mut Bundle) {
    let Some(dir) = skill_dir(home, name) else {
        b.skipped.push(Skipped { path: format!("skills/{name}"), reason: "스킬 폴더 없음".into() });
        return;
    };
    let root = fs::canonicalize(&dir).unwrap_or(dir);
    let mut paths = Vec::new();
    walk(&root, &root, &mut paths);
    let mut used = 0u64;
    for p in paths {
        let rel = p.strip_prefix(&root).unwrap_or(&p).to_string_lossy().replace('\\', "/");
        let bpath = format!("skills/{name}/{rel}");
        match read_text(&p, MAX_FILE) {
            Ok(content) => {
                let n = content.len() as u64;
                if used + n > MAX_SKILL || b.size + n > MAX_TOTAL {
                    b.skipped.push(Skipped { path: bpath, reason: "번들 크기 한도 초과".into() });
                    continue;
                }
                used += n;
                b.size += n;
                b.files.push(BundleFile { path: bpath, content });
            }
            Err(reason) => b.skipped.push(Skipped { path: bpath, reason }),
        }
    }
}

const SECRET_WORDS: &[&str] = &["token", "secret", "password", "passwd", "apikey", "api-key", "api_key", "key", "auth", "bearer", "credential"];

fn looks_secret_key(k: &str) -> bool {
    let k = k.to_ascii_lowercase();
    SECRET_WORDS.iter().any(|w| k.contains(w))
}

/// 인자 중 비밀값처럼 보이는 것을 자리표시자로 바꾼다: `--token xyz`, `--api-key=xyz`.
fn scrub_args(args: &[String]) -> Vec<String> {
    let mut out = Vec::with_capacity(args.len());
    let mut hide_next = false;
    for a in args {
        if hide_next {
            out.push("<비밀값>".into());
            hide_next = false;
            continue;
        }
        if let Some((k, _)) = a.split_once('=') {
            if k.starts_with('-') && looks_secret_key(k) {
                out.push(format!("{k}=<비밀값>"));
                continue;
            }
        }
        if a.starts_with('-') && looks_secret_key(a) {
            hide_next = true;
        }
        out.push(a.clone());
    }
    out
}

fn strip_query(url: &str) -> String {
    url.split(['?', '#']).next().unwrap_or_default().to_string()
}

fn keys(v: Option<&Value>) -> Vec<String> {
    let mut k: Vec<String> = v.and_then(Value::as_object).map(|m| m.keys().cloned().collect()).unwrap_or_default();
    k.sort();
    k
}

fn mcp_from_json(agent: &str, servers: &Value, home: &Path) -> Vec<McpServer> {
    let Some(map) = servers.as_object() else { return Vec::new() };
    map.iter()
        .map(|(name, v)| {
            let s = |k: &str| v.get(k).and_then(Value::as_str).unwrap_or_default().to_string();
            let args: Vec<String> = v.get("args").and_then(Value::as_array).map(|a| a.iter().filter_map(|x| x.as_str().map(String::from)).collect()).unwrap_or_default();
            let url = s("url");
            McpServer {
                name: name.clone(),
                agent: agent.into(),
                transport: if url.is_empty() { "stdio".into() } else { "http".into() },
                command: tilde(home, &s("command")),
                args: scrub_args(&args).iter().map(|a| tilde(home, a)).collect(),
                url: strip_query(&url),
                env_keys: keys(v.get("env")),
                header_keys: keys(v.get("headers").or_else(|| v.get("http_headers"))),
            }
        })
        .collect()
}

fn mcp_servers(home: &Path) -> Vec<McpServer> {
    let mut out = Vec::new();
    if let Some(v) = fs::read_to_string(home.join(".claude.json")).ok().and_then(|s| serde_json::from_str::<Value>(&s).ok()) {
        if let Some(m) = v.get("mcpServers") {
            out.extend(mcp_from_json("Claude Code", m, home));
        }
    }
    if let Some(t) = fs::read_to_string(home.join(".codex/config.toml")).ok().and_then(|s| s.parse::<toml::Table>().ok()) {
        if let Some(m) = t.get("mcp_servers") {
            let v = serde_json::to_value(m).unwrap_or(Value::Null);
            out.extend(mcp_from_json("Codex", &v, home));
        }
    }
    out
}

/// ADE 설정 폴더에서 설정 파일만 고른다.
fn add_ade_configs(home: &Path, b: &mut Bundle) {
    const ADES: &[(&str, &str)] = &[
        ("Herdr", ".config/herdr"),
        ("Orca", ".config/orca"),
        ("cmux", ".config/cmux"),
        ("zellij", ".config/zellij"),
        ("tmux", ".tmux.conf"),
        ("tmux", ".config/tmux"),
    ];
    const EXT: &[&str] = &["toml", "json", "yaml", "yml", "conf", "kdl", "lua"];
    const BLOCK: &[&str] = &["session", "snapshot", "state", "history", "release-notes", "log", "cache", "auth", "token", "secret"];
    for (name, rel) in ADES {
        let p = home.join(rel);
        let mut files = Vec::new();
        if p.is_dir() {
            walk(&p, &p, &mut files);
        } else if p.is_file() {
            files.push(p.clone());
        }
        for f in files {
            let fname = f.file_name().map(|n| n.to_string_lossy().to_lowercase()).unwrap_or_default();
            let ext_ok = f.extension().is_some_and(|e| EXT.contains(&e.to_string_lossy().as_ref())) || fname == ".tmux.conf";
            if !ext_ok || BLOCK.iter().any(|w| fname.contains(w)) {
                continue;
            }
            let rel_in = if p.is_dir() { f.strip_prefix(&p).unwrap_or(&f).to_string_lossy().to_string() } else { fname.clone() };
            let bpath = format!("ade/{}/{}", name.to_lowercase(), rel_in);
            match read_text(&f, MAX_CONFIG) {
                Ok(content) => {
                    b.size += content.len() as u64;
                    b.files.push(BundleFile { path: bpath, content });
                }
                Err(reason) => b.skipped.push(Skipped { path: bpath, reason }),
            }
        }
    }
}

/// 훅 정의에서 홈 안의 스크립트 경로를 뽑는다.
fn script_paths(def: &Value, home: &Path) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let h = home.to_string_lossy().to_string();
    let mut stack = vec![def];
    while let Some(v) = stack.pop() {
        match v {
            Value::Object(m) => {
                if let Some(cmd) = m.get("command").and_then(Value::as_str) {
                    for tok in cmd.split_whitespace() {
                        let t = tok.trim_matches(['\'', '"']);
                        let p = if let Some(r) = t.strip_prefix("~/") { home.join(r) } else { PathBuf::from(t) };
                        if p.to_string_lossy().starts_with(&h) && p.is_file() && !out.contains(&p) {
                            out.push(p);
                        }
                    }
                }
                stack.extend(m.values());
            }
            Value::Array(a) => stack.extend(a.iter()),
            _ => {}
        }
    }
    out
}

fn add_hooks(home: &Path, b: &mut Bundle) {
    let sources = [
        ("Claude Code", home.join(".claude/settings.json"), "hooks"),
        ("Codex", home.join(".codex/hooks.json"), "hooks"),
    ];
    for (agent, file, key) in sources {
        let Some(def) = fs::read_to_string(&file).ok().and_then(|s| serde_json::from_str::<Value>(&s).ok()).and_then(|v| v.get(key).cloned()) else {
            continue;
        };
        if def.as_object().is_none_or(|m| m.is_empty()) {
            continue;
        }
        let slug = if agent == "Codex" { "codex" } else { "claude" };
        for script in script_paths(&def, home) {
            let fname = script.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default();
            let bpath = format!("hooks/{slug}/{fname}");
            if b.files.iter().any(|f| f.path == bpath) {
                continue;
            }
            match read_text(&script, MAX_CONFIG) {
                Ok(content) => {
                    b.size += content.len() as u64;
                    b.files.push(BundleFile { path: bpath, content });
                }
                Err(reason) => b.skipped.push(Skipped { path: bpath, reason }),
            }
        }
        let text = tilde(home, &def.to_string());
        b.hooks.push(HookSet { agent: agent.into(), definition: serde_json::from_str(&text).unwrap_or(def) });
    }
}

pub fn collect_at(home: &Path, skills: &[String]) -> Bundle {
    let mut b = Bundle::default();
    for s in skills {
        add_skill(home, s, &mut b);
    }
    add_ade_configs(home, &mut b);
    add_hooks(home, &mut b);
    b.mcp = mcp_servers(home);
    for f in &mut b.files {
        f.content = tilde(home, &f.content);
    }
    b
}

#[tauri::command]
pub async fn collect_bundle(skills: Vec<String>) -> Result<Bundle, String> {
    tauri::async_runtime::spawn_blocking(move || collect_at(&home(), &skills)).await.map_err(|e| e.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn write(p: &Path, s: &str) {
        fs::create_dir_all(p.parent().unwrap()).unwrap();
        fs::write(p, s).unwrap();
    }

    #[test]
    fn collects_files_configs_hooks_and_mcp_without_secrets() {
        let tmp = tempfile::tempdir().unwrap();
        let h = tmp.path();
        let hs = h.to_string_lossy();
        write(&h.join(".codex/skills/mine/SKILL.md"), "---\nname: mine\n---\nuse it");
        write(&h.join(".codex/skills/mine/ref/a.md"), &format!("see {hs}/notes"));
        fs::write(h.join(".codex/skills/mine/img.bin"), [0u8, 1, 2]).unwrap();
        write(&h.join(".codex/skills/mine/.env"), "SECRET=1");
        write(&h.join(".config/herdr/config.toml"), "onboarding = false");
        write(&h.join(".config/herdr/session.json"), "{\"cwd\":\"/private\"}");
        write(&h.join(".config/herdr/herdr-server.log"), "log");
        write(&h.join(".claude/hooks/state.sh"), "#!/bin/sh\necho hi");
        write(
            &h.join(".claude/settings.json"),
            &format!(r#"{{"hooks":{{"SessionStart":[{{"hooks":[{{"type":"command","command":"bash '{hs}/.claude/hooks/state.sh' session"}}]}}]}},"model":"x"}}"#),
        );
        write(
            &h.join(".codex/config.toml"),
            "[mcp_servers.supa]\ncommand = \"npx\"\nargs = [\"-y\", \"@supabase/mcp\", \"--access-token\", \"sbp_123\", \"--api-key=abc\"]\n[mcp_servers.supa.env]\nSUPABASE_KEY = \"zzz\"\n[mcp_servers.remote]\nurl = \"https://x.dev/mcp?token=abc\"\n",
        );

        let b = collect_at(h, &["mine".into(), "../etc".into()]);
        let paths: Vec<_> = b.files.iter().map(|f| f.path.as_str()).collect();
        assert!(paths.contains(&"skills/mine/SKILL.md"));
        assert!(paths.contains(&"skills/mine/ref/a.md"));
        assert!(paths.contains(&"ade/herdr/config.toml"));
        assert!(paths.contains(&"hooks/claude/state.sh"));
        assert!(!paths.iter().any(|p| p.contains("session") || p.contains(".env") || p.contains(".log")));
        assert!(b.skipped.iter().any(|s| s.path == "skills/mine/img.bin"));
        assert!(b.files.iter().all(|f| !f.content.contains(hs.as_ref())));

        let supa = b.mcp.iter().find(|m| m.name == "supa").unwrap();
        assert_eq!(supa.args, ["-y", "@supabase/mcp", "--access-token", "<비밀값>", "--api-key=<비밀값>"]);
        assert_eq!(supa.env_keys, ["SUPABASE_KEY"]);
        let remote = b.mcp.iter().find(|m| m.name == "remote").unwrap();
        assert_eq!((remote.transport.as_str(), remote.url.as_str()), ("http", "https://x.dev/mcp"));

        assert_eq!(b.hooks.len(), 1);
        assert!(b.hooks[0].definition.to_string().contains("~/.claude/hooks/state.sh"));
        let all = serde_json::to_string(&b).unwrap();
        assert!(!all.contains("sbp_123") && !all.contains("zzz") && !all.contains("token=abc"));
    }
}

#[cfg(test)]
mod live {
    /// `cargo test print_bundle -- --ignored --nocapture`
    #[test]
    #[ignore]
    fn print_bundle() {
        let b = super::collect_at(&super::home(), &["cap".into(), "pstack".into()]);
        let summary = serde_json::json!({
            "files": b.files.len(), "size": b.size,
            "paths": b.files.iter().filter(|f| !f.path.starts_with("skills/pstack")).map(|f| f.path.clone()).collect::<Vec<_>>(),
            "skipped": b.skipped.len(),
            "mcp": b.mcp, "hooks": b.hooks.iter().map(|h| h.agent.clone()).collect::<Vec<_>>(),
        });
        println!("{}", serde_json::to_string_pretty(&summary).unwrap());
    }
}
