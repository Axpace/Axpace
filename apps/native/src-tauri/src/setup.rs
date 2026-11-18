use serde_json::{Value, json};
use std::path::{Path, PathBuf};

const PACKAGE: &str = "@agentclientprotocol/codex-acp";

fn adapter(path: &Path) -> Option<PathBuf> {
    let script = path.canonicalize().ok()?;
    (script.is_file() && script.ends_with(Path::new(PACKAGE).join("dist/index.js")))
        .then_some(script)
}

fn discover_in(dirs: &[PathBuf], node_name: &str, development: Option<&Path>) -> Value {
    let executable = dirs
        .iter()
        .filter(|dir| dir.is_absolute())
        .map(|dir| dir.join(node_name))
        .find(|path| path.is_file())
        .and_then(|path| path.canonicalize().ok());
    let global = dirs.iter().filter(|dir| dir.is_absolute()).find_map(|dir| {
        // Unix npm links the entry point; Windows puts packages beside its .cmd shim.
        [
            dir.join("codex-acp"),
            dir.join("node_modules").join(PACKAGE).join("dist/index.js"),
            dir.join("../lib/node_modules")
                .join(PACKAGE)
                .join("dist/index.js"),
        ]
        .iter()
        .find_map(|path| adapter(path))
    });
    let (installed, source) = if global.is_some() {
        (global, "global")
    } else {
        (development.and_then(adapter), "development")
    };
    match installed {
        Some(script) => {
            json!({"executable": executable, "args": [script], "source": source})
        }
        None => json!({"executable": executable, "args": [], "source": null}),
    }
}

pub fn discover() -> Value {
    let mut dirs: Vec<PathBuf> = std::env::var_os("PATH")
        .map(|paths| std::env::split_paths(&paths).collect())
        .unwrap_or_default();
    #[cfg(unix)]
    dirs.extend(["/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"].map(PathBuf::from));
    #[cfg(windows)]
    {
        if let Some(path) = std::env::var_os("APPDATA") {
            dirs.push(PathBuf::from(path).join("npm"));
        }
        if let Some(path) = std::env::var_os("ProgramFiles") {
            dirs.push(PathBuf::from(path).join("nodejs"));
        }
    }
    let development = cfg!(debug_assertions).then(|| {
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../node_modules")
            .join(PACKAGE)
            .join("dist/index.js")
    });
    discover_in(
        &dirs,
        if cfg!(windows) { "node.exe" } else { "node" },
        development.as_deref(),
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn package(root: &Path) -> PathBuf {
        let package = root.join(PACKAGE);
        std::fs::create_dir_all(package.join("dist")).unwrap();
        std::fs::write(package.join("dist/index.js"), "").unwrap();
        package.join("dist/index.js")
    }

    #[test]
    fn finds_unix_and_windows_npm_layouts_and_rechecks_removed_install() {
        for windows in [false, true] {
            let temp = tempfile::tempdir().unwrap();
            let bin = temp.path().join("bin");
            std::fs::create_dir(&bin).unwrap();
            let node = if windows { "node.exe" } else { "node" };
            std::fs::write(bin.join(node), "").unwrap();
            let prefix = temp.path().join("npm");
            let script = package(&if windows {
                prefix.join("node_modules")
            } else {
                temp.path().join("lib/node_modules")
            });
            let dirs = vec![bin, prefix];
            let result = discover_in(&dirs, node, None);
            assert_eq!(result["source"], "global");
            assert!(result["executable"].is_string());
            std::fs::remove_file(script).unwrap();
            assert_eq!(discover_in(&dirs, node, None)["args"], json!([]));
        }
    }

    #[test]
    fn reports_missing_node_and_distinguishes_development_package() {
        let temp = tempfile::tempdir().unwrap();
        let script = package(temp.path());
        let result = discover_in(&[], "node", Some(&script));
        assert!(result["executable"].is_null());
        assert_eq!(result["source"], "development");
        std::fs::remove_file(&script).unwrap();
        std::fs::create_dir(&script).unwrap();
        assert_eq!(discover_in(&[], "node", Some(&script))["args"], json!([]));
    }

    #[test]
    fn rejects_unrelated_scripts() {
        let temp = tempfile::tempdir().unwrap();
        let script = temp.path().join("index.js");
        std::fs::write(&script, "").unwrap();
        assert!(adapter(&script).is_none());
    }
}
