//! 설치된 스킬 목록과 출처.
//!
//! AI 없이 파일만 읽는다.
//! - `~/.agents/.skill-lock.json`: `npx skills` 가 남긴 출처 (저장소, 폴더 해시)
//! - `~/.agents/skills`, `~/.claude/skills`, `~/.codex/skills`: 실제 설치된 스킬 폴더
//! - `~/.claude/settings.json` 의 `enabledPlugins` + `~/.claude/plugins/known_marketplaces.json`: 플러그인

use serde::Serialize;
use serde_json::Value;
use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};

#[derive(Serialize, Clone, Debug, PartialEq)]
#[serde(tag = "kind", rename_all = "lowercase")]
pub enum SkillSource {
    /// `npx skills add <repo> --skill <name>` 으로 다시 설치할 수 있다.
    Skills { repo: String, url: String, hash: String },
    /// Claude Code 플러그인 `/plugin install <plugin>@<marketplace>`.
    #[allow(dead_code)]
    Plugin { plugin: String, marketplace: String, repo: String },
    /// 출처 기록이 없다. 직접 만들었거나 다른 도구가 넣은 스킬.
    Unknown { note: String },
}

#[derive(Serialize, Clone, Debug)]
pub struct InstalledSkill {
    pub name: String,
    /// 어느 에이전트 폴더에 있는지: "공용"(~/.agents), "Claude Code", "Codex"
    pub agents: Vec<String>,
    pub description: String,
    pub source: SkillSource,
}

#[derive(Serialize, Clone, Debug)]
pub struct PluginInfo {
    pub plugin: String,
    pub marketplace: String,
    pub repo: String,
}

#[derive(Serialize, Clone, Debug, Default)]
pub struct SkillInventory {
    pub skills: Vec<InstalledSkill>,
    pub plugins: Vec<PluginInfo>,
}

fn home() -> PathBuf {
    dirs::home_dir().unwrap_or_else(|| PathBuf::from("/"))
}

fn read_json(p: &Path) -> Option<Value> {
    serde_json::from_str(&fs::read_to_string(p).ok()?).ok()
}

/// SKILL.md frontmatter 의 description 첫 문장.
fn description_of(skill_md: &Path) -> String {
    let Ok(text) = fs::read_to_string(skill_md) else { return String::new() };
    let mut lines = text.lines();
    if lines.next().map(str::trim) != Some("---") {
        return String::new();
    }
    for line in lines {
        let l = line.trim();
        if l == "---" {
            break;
        }
        if let Some(rest) = l.strip_prefix("description:") {
            let d = rest.trim().trim_matches(['"', '\'']);
            let first = d.split_inclusive(['.', '。']).next().unwrap_or(d).trim();
            return first.chars().take(160).collect();
        }
    }
    String::new()
}

fn lock_entries(lock: &Value) -> BTreeMap<String, SkillSource> {
    let mut out = BTreeMap::new();
    if let Some(map) = lock.get("skills").and_then(Value::as_object) {
        for (name, v) in map {
            let s = |k: &str| v.get(k).and_then(Value::as_str).unwrap_or_default().to_string();
            let repo = s("source");
            if repo.is_empty() {
                continue;
            }
            out.insert(name.clone(), SkillSource::Skills { repo, url: s("sourceUrl"), hash: s("skillFolderHash") });
        }
    }
    out
}

fn plugins(home: &Path) -> Vec<PluginInfo> {
    let markets = read_json(&home.join(".claude/plugins/known_marketplaces.json")).unwrap_or(Value::Null);
    let enabled = read_json(&home.join(".claude/settings.json"))
        .and_then(|s| s.get("enabledPlugins").cloned())
        .unwrap_or(Value::Null);
    let Some(enabled) = enabled.as_object() else { return Vec::new() };
    enabled
        .iter()
        .filter(|(_, on)| on.as_bool() != Some(false))
        .filter_map(|(id, _)| {
            let (plugin, marketplace) = id.split_once('@')?;
            let repo = markets
                .get(marketplace)
                .and_then(|m| m.pointer("/source/repo").or_else(|| m.pointer("/source/url")))
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_string();
            Some(PluginInfo { plugin: plugin.into(), marketplace: marketplace.into(), repo })
        })
        .collect()
}

/// 스킬 폴더 이름 목록. 숨김 폴더와 claude.ai 동기화 폴더(`synced`)는 뺀다.
fn skill_dirs(dir: &Path) -> Vec<(String, PathBuf)> {
    let Ok(entries) = fs::read_dir(dir) else { return Vec::new() };
    let mut out: Vec<_> = entries
        .flatten()
        .filter_map(|e| {
            let name = e.file_name().to_string_lossy().to_string();
            if name.starts_with('.') || name == "synced" {
                return None;
            }
            let path = e.path();
            path.join("SKILL.md").is_file().then_some((name, path))
        })
        .collect();
    out.sort_by(|a, b| a.0.cmp(&b.0));
    out
}

pub fn inventory_at(home: &Path) -> SkillInventory {
    let lock = read_json(&home.join(".agents/.skill-lock.json")).map(|v| lock_entries(&v)).unwrap_or_default();
    let roots = [
        (".agents/skills", "공용"),
        (".claude/skills", "Claude Code"),
        (".codex/skills", "Codex"),
    ];
    let mut by_name: BTreeMap<String, InstalledSkill> = BTreeMap::new();
    for (rel, agent) in roots {
        for (name, path) in skill_dirs(&home.join(rel)) {
            let entry = by_name.entry(name.clone()).or_insert_with(|| {
                let real = fs::canonicalize(&path).unwrap_or(path.clone());
                let source = lock.get(&name).cloned().unwrap_or_else(|| {
                    // 다른 도구가 자기 폴더에서 링크해 넣은 스킬 (예: ~/.cua-driver/skills/...)
                    let note = real
                        .strip_prefix(home)
                        .ok()
                        .and_then(|r| r.components().next())
                        .map(|c| c.as_os_str().to_string_lossy().to_string())
                        .filter(|top| ![".agents", ".claude", ".codex"].contains(&top.as_str()))
                        .map(|top| format!("{top} 이(가) 설치"))
                        .unwrap_or_else(|| "출처 기록 없음".into());
                    SkillSource::Unknown { note }
                });
                InstalledSkill { name: name.clone(), agents: Vec::new(), description: description_of(&real.join("SKILL.md")), source }
            });
            // ~/.claude/skills/x -> ~/.agents/skills/x 링크면 같은 스킬을 Claude Code 도 쓴다.
            if !entry.agents.iter().any(|a| a == agent) {
                entry.agents.push(agent.to_string());
            }
        }
    }
    SkillInventory { skills: by_name.into_values().collect(), plugins: plugins(home) }
}

#[tauri::command]
pub async fn skill_inventory() -> Result<SkillInventory, String> {
    tauri::async_runtime::spawn_blocking(|| inventory_at(&home())).await.map_err(|e| e.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn write(p: &Path, s: &str) {
        fs::create_dir_all(p.parent().unwrap()).unwrap();
        fs::write(p, s).unwrap();
    }

    #[test]
    fn reads_lock_folders_and_plugins() {
        let tmp = tempfile::tempdir().unwrap();
        let h = tmp.path();
        write(
            &h.join(".agents/.skill-lock.json"),
            r#"{"version":3,"skills":{"basin":{"source":"cloudflare/skills","sourceType":"github","sourceUrl":"https://github.com/cloudflare/skills.git","skillFolderHash":"abc"}}}"#,
        );
        write(&h.join(".agents/skills/basin/SKILL.md"), "---\nname: basin\ndescription: \"Build analytics. More text.\"\n---\n");
        write(&h.join(".codex/skills/mine/SKILL.md"), "---\nname: mine\ndescription: My own skill\n---\n");
        write(&h.join(".claude/skills/synced/x/SKILL.md"), "---\n---\n");
        fs::create_dir_all(h.join(".claude/skills")).unwrap();
        #[cfg(unix)]
        std::os::unix::fs::symlink(h.join(".agents/skills/basin"), h.join(".claude/skills/basin")).unwrap();
        write(&h.join(".claude/settings.json"), r#"{"enabledPlugins":{"cloudflare@cf-market":true,"off@m":false}}"#);
        write(&h.join(".claude/plugins/known_marketplaces.json"), r#"{"cf-market":{"source":{"source":"github","repo":"cloudflare/plugins"}}}"#);

        let inv = inventory_at(h);
        let names: Vec<_> = inv.skills.iter().map(|s| s.name.as_str()).collect();
        assert_eq!(names, ["basin", "mine"]);
        let basin = &inv.skills[0];
        assert_eq!(basin.description, "Build analytics.");
        assert_eq!(basin.agents, ["공용", "Claude Code"]);
        assert!(matches!(&basin.source, SkillSource::Skills { repo, .. } if repo == "cloudflare/skills"));
        assert!(matches!(inv.skills[1].source, SkillSource::Unknown { .. }));
        assert_eq!(inv.plugins.len(), 1);
        assert_eq!(inv.plugins[0].repo, "cloudflare/plugins");
    }
}

#[cfg(test)]
mod live {
    /// `cargo test print_inventory -- --ignored --nocapture`
    #[test]
    #[ignore]
    fn print_inventory() {
        let inv = super::inventory_at(&super::home());
        println!("{}", serde_json::to_string(&inv).unwrap());
    }
}
