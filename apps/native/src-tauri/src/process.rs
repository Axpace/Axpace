use process_wrap::tokio::{ChildWrapper, CommandWrap, KillOnDrop};
use std::{path::PathBuf, process::Stdio};

#[derive(Clone, serde::Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Launch {
    pub executable: PathBuf,
    pub args: Vec<String>,
    pub cwd: PathBuf,
}

impl Launch {
    pub fn validate(mut self) -> Result<Self, String> {
        if !self.executable.is_absolute() || !self.cwd.is_absolute() {
            return Err("실행 파일과 작업 폴더는 전체 경로로 지정하세요.".into());
        }
        self.executable = self
            .executable
            .canonicalize()
            .map_err(|_| "실행 파일을 찾을 수 없습니다.")?;
        self.cwd = self
            .cwd
            .canonicalize()
            .map_err(|_| "작업 폴더를 찾을 수 없습니다.")?;
        if !self.executable.is_file() || !self.cwd.is_dir() {
            return Err("실행 파일과 작업 폴더의 종류를 확인하세요.".into());
        }
        if self.args.len() > 64
            || self
                .args
                .iter()
                .any(|arg| arg.len() > 8192 || arg.contains('\0'))
        {
            return Err("실행 인자가 너무 길거나 유효하지 않습니다.".into());
        }
        Ok(self)
    }

    pub fn spawn(&self) -> std::io::Result<Box<dyn ChildWrapper>> {
        let mut command = CommandWrap::with_new(&self.executable, |cmd| {
            cmd.args(&self.args)
                .current_dir(&self.cwd)
                .env_clear()
                .stdin(Stdio::piped())
                .stdout(Stdio::piped())
                .stderr(Stdio::piped());
            // Keep OS paths and the user's Codex login; never inherit provider/server secret variables.
            for name in [
                "PATH",
                "HOME",
                "USERPROFILE",
                "APPDATA",
                "LOCALAPPDATA",
                "SYSTEMROOT",
                "WINDIR",
                "TMP",
                "TEMP",
                "TMPDIR",
                "LANG",
                "LC_ALL",
                "XDG_CONFIG_HOME",
                "XDG_DATA_HOME",
                "XDG_CACHE_HOME",
                "CODEX_HOME",
            ] {
                if let Some(value) = std::env::var_os(name) {
                    cmd.env(name, value);
                }
            }
            cmd.env("INITIAL_AGENT_MODE", "read-only");
        });
        #[cfg(unix)]
        command.wrap(process_wrap::tokio::ProcessGroup::leader());
        #[cfg(windows)]
        command
            .wrap(process_wrap::tokio::CreationFlags(0x08000000))
            .wrap(process_wrap::tokio::JobObject);
        command.wrap(KillOnDrop).spawn()
    }
}
