use super::*;
use std::path::{Path, PathBuf};

fn node() -> PathBuf {
    std::env::split_paths(&std::env::var_os("PATH").expect("PATH"))
        .map(|path| path.join(if cfg!(windows) { "node.exe" } else { "node" }))
        .find(|path| path.is_file())
        .expect("Node.js is required for ACP integration tests")
}

fn launch(cwd: &Path) -> Launch {
    Launch {
        executable: node(),
        args: vec![
            PathBuf::from(env!("CARGO_MANIFEST_DIR"))
                .join("tests/fixtures/agent.mjs")
                .to_string_lossy()
                .into_owned(),
        ],
        cwd: cwd.into(),
    }
    .validate()
    .unwrap()
}

async fn next(events: &mut mpsc::UnboundedReceiver<Value>, kind: &str) -> Value {
    timeout(Duration::from_secs(5), async {
        loop {
            let event = events.recv().await.expect("event stream ended");
            if event["type"] == kind {
                return event;
            }
        }
    })
    .await
    .expect("timed out waiting for ACP event")
}

#[tokio::test]
async fn streams_permissions_denial_cancellation_and_cleanup() {
    let dir = tempfile::tempdir().unwrap();
    let (commands, rx) = mpsc::channel(32);
    let (stop, stopped) = watch::channel(false);
    let (events, mut received) = mpsc::unbounded_channel();
    let running = tokio::spawn(run(
        launch(dir.path()),
        rx,
        stopped,
        Arc::new(move |value| {
            events.send(value).unwrap();
        }),
    ));
    let init = next(&mut received, "initialized").await;
    assert_eq!(init["response"]["_meta"]["secretLeaked"], false);
    assert_eq!(init["response"]["authMethods"].as_array().unwrap().len(), 1);
    assert_eq!(init["response"]["authMethods"][0]["id"], "browser");
    next(&mut received, "session").await;
    commands
        .send(Command::Prompt {
            text: "hello".into(),
        })
        .await
        .unwrap();
    assert_eq!(
        next(&mut received, "update").await["notification"]["update"]["content"]["text"],
        "Hello "
    );
    assert_eq!(
        next(&mut received, "update").await["notification"]["update"]["content"]["text"],
        "world"
    );
    next(&mut received, "idle").await;

    commands
        .send(Command::Prompt {
            text: "permission".into(),
        })
        .await
        .unwrap();
    let approval = next(&mut received, "permission").await;
    let id = approval["id"].as_str().unwrap().to_owned();
    commands
        .send(Command::Permission {
            id: id.clone(),
            option: Some("forged-option".into()),
        })
        .await
        .unwrap();
    next(&mut received, "error").await;
    commands
        .send(Command::Permission { id, option: None })
        .await
        .unwrap();
    let denied = next(&mut received, "update").await;
    assert!(
        denied["notification"]["update"]["content"]["text"]
            .as_str()
            .unwrap()
            .contains("cancelled")
    );
    next(&mut received, "idle").await;

    commands
        .send(Command::Prompt {
            text: "permission".into(),
        })
        .await
        .unwrap();
    let stale = next(&mut received, "permission").await;
    commands.send(Command::Cancel).await.unwrap();
    assert_eq!(
        next(&mut received, "complete").await["response"]["stopReason"],
        "cancelled"
    );
    commands
        .send(Command::Permission {
            id: stale["id"].as_str().unwrap().into(),
            option: Some("allow".into()),
        })
        .await
        .unwrap();
    next(&mut received, "error").await;
    stop.send(true).unwrap();
    timeout(Duration::from_secs(5), running)
        .await
        .unwrap()
        .unwrap()
        .unwrap();
    #[cfg(unix)]
    for key in ["pid", "childPid"] {
        let pid = init["response"]["_meta"][key].as_u64().unwrap();
        assert!(
            !std::process::Command::new("kill")
                .args(["-0", &pid.to_string()])
                .output()
                .unwrap()
                .status
                .success(),
            "process {pid} was left running"
        );
    }
}

#[tokio::test]
async fn crash_reports_failure_and_disconnect_interrupts_active_prompt() {
    for prompt in ["crash", "hang"] {
        let dir = tempfile::tempdir().unwrap();
        let (commands, rx) = mpsc::channel(32);
        let (stop, stopped) = watch::channel(false);
        let (events, mut received) = mpsc::unbounded_channel();
        let running = tokio::spawn(run(
            launch(dir.path()),
            rx,
            stopped,
            Arc::new(move |value| {
                let _ = events.send(value);
            }),
        ));
        next(&mut received, "session").await;
        commands
            .send(Command::Prompt {
                text: prompt.into(),
            })
            .await
            .unwrap();
        next(&mut received, "working").await;
        if prompt == "hang" {
            stop.send(true).unwrap();
        }
        let result = timeout(Duration::from_secs(5), running)
            .await
            .unwrap()
            .unwrap();
        assert_eq!(result.is_err(), prompt == "crash");
    }
}

#[test]
fn rejects_relative_or_wrong_kind_paths_and_nul_arguments() {
    let dir = tempfile::tempdir().unwrap();
    let mut spec = launch(dir.path());
    spec.executable = "node".into();
    assert!(spec.validate().is_err());
    let mut spec = launch(dir.path());
    spec.cwd = node();
    assert!(spec.validate().is_err());
    let mut spec = launch(dir.path());
    spec.args = vec!["bad\0arg".into()];
    assert!(spec.validate().is_err());
}

#[tokio::test]
#[ignore = "Explicit smoke test of the installed Codex adapter; never sends a model prompt"]
async fn real_codex_initializes_and_creates_a_session() {
    let dir = tempfile::tempdir().unwrap();
    let mut spec = launch(dir.path());
    spec.args = vec![
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../node_modules/@agentclientprotocol/codex-acp/dist/index.js")
            .canonicalize()
            .unwrap()
            .to_string_lossy()
            .into_owned(),
    ];
    let (_commands, rx) = mpsc::channel(32);
    let (stop, stopped) = watch::channel(false);
    let (events, mut received) = mpsc::unbounded_channel();
    let running = tokio::spawn(run(
        spec,
        rx,
        stopped,
        Arc::new(move |value| {
            let _ = events.send(value);
        }),
    ));
    let init = next(&mut received, "initialized").await;
    assert_eq!(init["response"]["protocolVersion"], 1);
    let session = timeout(Duration::from_secs(40), async {
        loop {
            let event = received.recv().await.expect("connection closed");
            if event["type"] == "error" {
                panic!("Codex session failed: {}", event["message"]);
            }
            if event["type"] == "session" {
                break event;
            }
        }
    })
    .await
    .unwrap();
    assert!(session["session"]["sessionId"].is_string());
    stop.send(true).unwrap();
    running.await.unwrap().unwrap();
}
