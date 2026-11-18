#[cfg(desktop)]
mod acp;
mod cloud;
#[cfg(desktop)]
mod process;
#[cfg(desktop)]
mod setup;

#[tauri::command]
fn platform() -> &'static str {
    std::env::consts::OS
}

#[cfg(desktop)]
mod desktop {
    use super::{acp, process, setup};
    use serde_json::{Value, json};
    use std::sync::{Arc, Mutex};
    use tauri::{Manager, State, ipc::Channel};
    use tokio::sync::{mpsc, watch};

    pub struct Handle {
        commands: mpsc::Sender<acp::Command>,
        stop: watch::Sender<bool>,
        done: watch::Receiver<bool>,
    }
    #[derive(Default)]
    pub struct Runtime(Mutex<Option<Handle>>);

    #[tauri::command]
    pub async fn launch_defaults() -> Result<Value, String> {
        tauri::async_runtime::spawn_blocking(setup::discover)
            .await
            .map_err(|_| "설치 상태를 확인하지 못했습니다.".into())
    }

    #[tauri::command]
    pub fn connect_agent(
        launch: process::Launch,
        events: Channel<Value>,
        runtime: State<'_, Runtime>,
    ) -> Result<(), String> {
        let launch = launch.validate()?;
        let mut state = runtime
            .0
            .lock()
            .map_err(|_| "실행 상태를 읽을 수 없습니다.")?;
        if state.as_ref().is_some_and(|h| !*h.done.borrow()) {
            return Err("기존 연결을 먼저 종료하세요.".into());
        }
        let (commands, rx) = mpsc::channel(32);
        let (stop, stopped) = watch::channel(false);
        let (done_tx, done) = watch::channel(false);
        *state = Some(Handle {
            commands,
            stop,
            done,
        });
        let emit: acp::Emit = Arc::new(move |event| {
            let _ = events.send(event);
        });
        tauri::async_runtime::spawn(async move {
            if let Err(message) = acp::run(launch, rx, stopped, emit.clone()).await {
                emit(json!({"type":"error", "message":message}));
            }
            emit(json!({"type":"closed"}));
            let _ = done_tx.send(true);
        });
        Ok(())
    }

    #[tauri::command]
    pub fn agent_command(command: acp::Command, runtime: State<'_, Runtime>) -> Result<(), String> {
        let state = runtime
            .0
            .lock()
            .map_err(|_| "실행 상태를 읽을 수 없습니다.")?;
        let handle = state.as_ref().ok_or("연결된 에이전트가 없습니다.")?;
        handle
            .commands
            .try_send(command)
            .map_err(|_| "연결이 종료됐거나 요청이 많습니다. 잠시 후 다시 시도하세요.".into())
    }

    pub async fn shutdown(mut handle: Handle) {
        let _ = handle.stop.send(true);
        let _ = handle.done.wait_for(|done| *done).await;
    }

    #[tauri::command]
    pub async fn disconnect_agent(runtime: State<'_, Runtime>) -> Result<(), String> {
        let (stop, mut done) = {
            let state = runtime
                .0
                .lock()
                .map_err(|_| "실행 상태를 읽을 수 없습니다.")?;
            let Some(handle) = state.as_ref() else {
                return Ok(());
            };
            (handle.stop.clone(), handle.done.clone())
        };
        let _ = stop.send(true);
        let _ = done.wait_for(|done| *done).await;
        Ok(())
    }

    pub fn run() {
        let app = tauri::Builder::default()
            .plugin(tauri_plugin_fs::init())
            .plugin(tauri_plugin_dialog::init())
            .plugin(tauri_plugin_opener::init())
            .manage(super::cloud::Cloud::default())
            .manage(Runtime::default())
            .invoke_handler(tauri::generate_handler![
                super::platform,
                super::cloud::cloud_request,
                super::cloud::clear_cloud_session,
                launch_defaults,
                connect_agent,
                agent_command,
                disconnect_agent
            ])
            .build(tauri::generate_context!())
            .expect("Unable to build Axpace");
        app.run(|app, event| {
            if let tauri::RunEvent::ExitRequested { api, .. } = event {
                let handle = app.state::<Runtime>().0.lock().unwrap().take();
                if let Some(handle) = handle {
                    api.prevent_exit();
                    let app = app.clone();
                    tauri::async_runtime::spawn(async move {
                        shutdown(handle).await;
                        app.exit(0);
                    });
                }
            }
        });
    }
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    #[cfg(desktop)]
    desktop::run();
    #[cfg(mobile)]
    tauri::Builder::default()
        .plugin(tauri_plugin_fs::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .manage(cloud::Cloud::default())
        .invoke_handler(tauri::generate_handler![
            platform,
            cloud::cloud_request,
            cloud::clear_cloud_session
        ])
        .run(tauri::generate_context!())
        .expect("Unable to run Axpace");
}
