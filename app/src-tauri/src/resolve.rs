//! 출처 기록이 없는 스킬의 출처를 찾는다 (보내는 사람 쪽).
//!
//! 1. 에이전트(claude)가 웹 검색으로 후보 GitHub 저장소와 SKILL.md 경로를 낸다.
//! 2. 앱이 후보의 SKILL.md 를 raw.githubusercontent.com 에서 받아 로컬 파일과 비교한다.
//! 3. 내용이 같을 때만 출처로 확정한다. 추측은 남기지 않는다.

use crate::scan::{extract_object, home, joined_path, run_capture, which};
use serde::Serialize;
use serde_json::{json, Value};
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

const ROOTS: &[&str] = &[".agents/skills", ".claude/skills", ".codex/skills"];
const AGENT_TIMEOUT: Duration = Duration::from_secs(8 * 60);
const FETCH_TIMEOUT: Duration = Duration::from_secs(20);

#[derive(Serialize, Debug)]
pub struct Resolution {
    name: String,
    /// 확정된 저장소 (owner/repo). 없으면 null.
    repo: Option<String>,
    url: String,
    /// 확인 결과 설명: "SKILL.md 일치", "후보 내용이 다름", "후보 없음" 등
    reason: String,
}

fn skill_dir(name: &str) -> Option<PathBuf> {
    if name.contains('/') || name.contains("..") || name.starts_with('.') {
        return None;
    }
    let h = home();
    ROOTS.iter().map(|r| h.join(r).join(name)).find(|p| p.join("SKILL.md").is_file())
}

/// SKILL.md 의 frontmatter (앞 40줄까지).
fn frontmatter(path: &Path) -> String {
    let text = fs::read_to_string(path).unwrap_or_default();
    text.lines().take(40).collect::<Vec<_>>().join("\n")
}

fn normalize(s: &str) -> String {
    s.replace("\r\n", "\n").trim().to_string()
}

fn valid_repo(repo: &str) -> bool {
    let mut parts = repo.split('/');
    let ok = |p: Option<&str>| p.is_some_and(|s| !s.is_empty() && s.chars().all(|c| c.is_ascii_alphanumeric() || "-_.".contains(c)));
    ok(parts.next()) && ok(parts.next()) && parts.next().is_none()
}

fn valid_path(path: &str) -> bool {
    path.ends_with("SKILL.md") && !path.contains("..") && !path.starts_with('/') && path.chars().all(|c| c.is_ascii_alphanumeric() || "-_./".contains(c))
}

fn fetch_raw(repo: &str, path: &str) -> Option<String> {
    let url = format!("https://raw.githubusercontent.com/{repo}/HEAD/{path}");
    let mut cmd = Command::new("/usr/bin/curl");
    cmd.args(["-fsSL", "--max-time", "15", "--max-filesize", "1048576", &url]);
    run_capture(&mut cmd, FETCH_TIMEOUT).ok()
}

const SCHEMA: &str = r#"{
  "type": "object",
  "additionalProperties": false,
  "required": ["results"],
  "properties": {
    "results": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name", "candidates"],
        "properties": {
          "name": { "type": "string" },
          "candidates": {
            "type": "array",
            "items": {
              "type": "object",
              "additionalProperties": false,
              "required": ["repo", "path"],
              "properties": {
                "repo": { "type": "string", "description": "GitHub owner/repo" },
                "path": { "type": "string", "description": "저장소 안의 SKILL.md 경로, 예: skills/foo/SKILL.md" }
              }
            }
          }
        }
      }
    }
  }
}"#;

fn ask_agent(skills: &[(String, String)]) -> Result<Value, String> {
    let bin = which("claude").ok_or("출처 찾기에는 claude CLI가 필요합니다.")?;
    let list: Vec<Value> = skills.iter().map(|(n, fm)| json!({ "name": n, "frontmatter": fm })).collect();
    let prompt = format!(
        "아래 에이전트 스킬들의 원본 공개 GitHub 저장소를 찾아라.\n\
         - 웹 검색으로 찾고, 저장소 안의 SKILL.md 경로까지 확인해 후보로 낸다. 스킬마다 후보는 3개까지.\n\
         - skills.sh, GitHub 검색 결과를 우선한다. 확신이 없어도 그럴듯한 후보는 내되, 지어내지는 않는다. 못 찾으면 빈 배열.\n\
         - 앱이 후보 파일을 받아 로컬 파일과 비교해 확인하므로 정확한 경로가 중요하다.\n\n{}",
        serde_json::to_string_pretty(&list).unwrap_or_default()
    );
    let mut cmd = Command::new(bin);
    cmd.current_dir(home())
        .env("PATH", joined_path())
        .arg("-p")
        .arg(prompt)
        .args(["--output-format", "json", "--no-session-persistence"])
        .args(["--json-schema", SCHEMA])
        .args(["--tools", "WebSearch,WebFetch"])
        .args(["--allowedTools", "WebSearch", "WebFetch"]);
    let out = run_capture(&mut cmd, AGENT_TIMEOUT)?;
    let env: Value = serde_json::from_str(out.trim()).map_err(|e| format!("claude 출력 해석 실패: {e}"))?;
    if env.get("is_error").and_then(Value::as_bool) == Some(true) {
        return Err(env.get("result").and_then(Value::as_str).unwrap_or("claude 실행 실패").into());
    }
    match env.get("structured_output") {
        Some(v @ Value::Object(_)) => Ok(v.clone()),
        _ => extract_object(env.get("result").and_then(Value::as_str).unwrap_or_default()),
    }
}

/// 후보 중 로컬 SKILL.md 와 내용이 같은 것을 고른다.
fn verify(local: &str, candidates: &[(String, String)], fetch: &dyn Fn(&str, &str) -> Option<String>) -> (Option<(String, String)>, String) {
    let want = normalize(local);
    let mut tried = 0;
    for (repo, path) in candidates {
        if !valid_repo(repo) || !valid_path(path) {
            continue;
        }
        tried += 1;
        if let Some(remote) = fetch(repo, path) {
            if normalize(&remote) == want {
                return (Some((repo.clone(), path.clone())), "SKILL.md 일치".into());
            }
        }
    }
    let reason = if tried == 0 { "후보 없음" } else { "후보 내용이 로컬과 다름" };
    (None, reason.into())
}

fn resolve_blocking(names: Vec<String>) -> Result<Vec<Resolution>, String> {
    let found: Vec<(String, PathBuf)> = names.into_iter().filter_map(|n| skill_dir(&n).map(|d| (n, d))).collect();
    if found.is_empty() {
        return Ok(Vec::new());
    }
    let asked: Vec<(String, String)> = found.iter().map(|(n, d)| (n.clone(), frontmatter(&d.join("SKILL.md")))).collect();
    let answer = ask_agent(&asked)?;
    let results = answer.get("results").and_then(Value::as_array).cloned().unwrap_or_default();

    let mut out = Vec::new();
    for (name, dir) in &found {
        let local = fs::read_to_string(dir.join("SKILL.md")).unwrap_or_default();
        let cands: Vec<(String, String)> = results
            .iter()
            .filter(|r| r.get("name").and_then(Value::as_str) == Some(name))
            .flat_map(|r| r.get("candidates").and_then(Value::as_array).cloned().unwrap_or_default())
            .filter_map(|c| Some((c.get("repo")?.as_str()?.trim().to_string(), c.get("path")?.as_str()?.trim().trim_start_matches('/').to_string())))
            .take(3)
            .collect();
        let (hit, reason) = verify(&local, &cands, &fetch_raw);
        out.push(match hit {
            Some((repo, _path)) => Resolution { name: name.clone(), url: format!("https://github.com/{repo}.git"), repo: Some(repo), reason },
            None => Resolution { name: name.clone(), repo: None, url: String::new(), reason },
        });
    }
    Ok(out)
}

#[tauri::command]
pub async fn resolve_skill_sources(names: Vec<String>) -> Result<Vec<Resolution>, String> {
    tauri::async_runtime::spawn_blocking(move || resolve_blocking(names)).await.map_err(|e| e.to_string())?
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn verifies_only_identical_content() {
        let local = "---\nname: x\n---\nbody\n";
        let fetch = |repo: &str, _p: &str| match repo {
            "good/repo" => Some("---\r\nname: x\r\n---\r\nbody".to_string()),
            "other/repo" => Some("different".to_string()),
            _ => None,
        };
        let c = |r: &str| (r.to_string(), "skills/x/SKILL.md".to_string());
        assert_eq!(verify(local, &[c("other/repo"), c("good/repo")], &fetch).0.unwrap().0, "good/repo");
        assert_eq!(verify(local, &[c("other/repo")], &fetch).1, "후보 내용이 로컬과 다름");
        assert_eq!(verify(local, &[c("bad repo"), ("a/b".into(), "../SKILL.md".into())], &fetch).1, "후보 없음");
    }

    #[test]
    fn rejects_unsafe_names() {
        assert!(skill_dir("../x").is_none());
        assert!(skill_dir(".hidden").is_none());
        assert!(valid_repo("cloudflare/skills") && !valid_repo("a/b/c") && !valid_repo("$(x)/y"));
    }
}

#[cfg(test)]
mod live {
    /// `cargo test live_resolve -- --ignored --nocapture`
    #[test]
    #[ignore]
    fn live_resolve() {
        let r = super::resolve_blocking(vec!["pstack".into(), "karpathy-guidelines".into(), "aws-cdk".into()]).unwrap();
        println!("{}", serde_json::to_string_pretty(&r).unwrap());
    }
}
