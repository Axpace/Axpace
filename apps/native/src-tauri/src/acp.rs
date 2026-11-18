use crate::process::Launch;

#[cfg(test)]
#[path = "acp_tests.rs"]
mod tests;
use agent_client_protocol::{
    Agent, ByteStreams, Client, ConnectionTo,
    schema::{ProtocolVersion, v1::*},
};
use serde_json::{Value, json};
use std::{
    collections::HashMap,
    future::Future,
    pin::Pin,
    sync::{
        Arc, Mutex,
        atomic::{AtomicU64, Ordering},
    },
    time::Duration,
};
use tokio::{
    sync::{mpsc, oneshot, watch},
    time::{Instant, timeout},
};
use tokio_util::compat::{TokioAsyncReadCompatExt, TokioAsyncWriteCompatExt};

pub type Emit = Arc<dyn Fn(Value) + Send + Sync>;
#[derive(serde::Deserialize)]
#[serde(tag = "type", rename_all = "camelCase", deny_unknown_fields)]
pub enum Command {
    Prompt { text: String },
    Authenticate { method: String },
    Mode { mode: String },
    Cancel,
    Permission { id: String, option: Option<String> },
}
struct PendingPermission {
    options: Vec<String>,
    reply: oneshot::Sender<Option<String>>,
}
#[derive(Default)]
struct PermissionState {
    session: Option<SessionId>,
    requests: HashMap<String, PendingPermission>,
}
impl PermissionState {
    fn clear(&mut self) {
        self.session = None;
        self.requests.clear();
    }
}
type Permissions = Arc<Mutex<PermissionState>>;
static NEXT_PERMISSION: AtomicU64 = AtomicU64::new(1);

fn failure(error: agent_client_protocol::Error) -> Value {
    // Protocol error data can contain prompts or credentials; don't expose raw diagnostic payloads.
    json!({"type":"error", "message":format!("에이전트 요청에 실패했습니다 ({}). 로그인과 실행 설정을 확인하세요.", error.code)})
}
async fn new_session(
    cx: &ConnectionTo<Agent>,
    cwd: std::path::PathBuf,
    emit: &Emit,
) -> Option<SessionId> {
    match timeout(
        Duration::from_secs(30),
        cx.send_request(NewSessionRequest::new(cwd)).block_task(),
    )
    .await
    {
        Ok(Ok(session)) => {
            emit(json!({"type":"session", "session":session}));
            Some(session.session_id)
        }
        Ok(Err(error)) => {
            emit(failure(error));
            None
        }
        Err(_) => {
            emit(
                json!({"type":"error", "message":"세션 생성 시간이 초과됐습니다. 연결을 끊고 다시 시도하세요."}),
            );
            None
        }
    }
}

pub async fn run(
    launch: Launch,
    mut commands: mpsc::Receiver<Command>,
    mut stop: watch::Receiver<bool>,
    emit: Emit,
) -> Result<(), String> {
    let mut child = launch
        .spawn()
        .map_err(|_| "에이전트를 시작하지 못했습니다. 실행 파일과 권한을 확인하세요.")?;
    let stdin = child
        .stdin()
        .take()
        .ok_or("에이전트 입력을 열지 못했습니다.")?;
    let stdout = child
        .stdout()
        .take()
        .ok_or("에이전트 출력을 열지 못했습니다.")?;
    let mut stderr = child
        .stderr()
        .take()
        .ok_or("에이전트 진단 출력을 열지 못했습니다.")?;
    let pending: Permissions = Arc::new(Mutex::new(PermissionState::default()));
    let permission_store = pending.clone();
    let permission_events = emit.clone();
    let updates = emit.clone();
    let command_pending = pending.clone();
    let connection = Client.builder()
        .name("axpace")
        .on_receive_notification(async move |notification: SessionNotification, _| {
            updates(json!({"type":"update", "notification":notification}));
            Ok(())
        }, agent_client_protocol::on_receive_notification!())
        .on_receive_request(async move |request: RequestPermissionRequest, responder, cx| {
            let id = NEXT_PERMISSION.fetch_add(1, Ordering::Relaxed).to_string();
            let (reply, answer) = oneshot::channel();
            {
                let mut pending = permission_store.lock().unwrap();
                if pending.session.as_ref() != Some(&request.session_id) {
                    return responder.respond(RequestPermissionResponse::new(RequestPermissionOutcome::Cancelled));
                }
                pending.requests.insert(id.clone(), PendingPermission {
                    options: request.options.iter().map(|x| x.option_id.to_string()).collect(), reply,
                });
            }
            permission_events(json!({"type":"permission", "id":id, "request":request}));
            let pending = permission_store.clone();
            let emit = permission_events.clone();
            // Keep processing protocol cancellation while a human decides.
            cx.spawn(async move {
                let selected = timeout(Duration::from_secs(300), answer).await.ok().and_then(Result::ok).flatten();
                pending.lock().unwrap().requests.remove(&id);
                let outcome = match selected {
                    Some(option) => RequestPermissionOutcome::Selected(SelectedPermissionOutcome::new(option)),
                    None => RequestPermissionOutcome::Cancelled,
                };
                emit(json!({"type":"permissionResolved", "id":id}));
                responder.respond(RequestPermissionResponse::new(outcome))
            })
        }, agent_client_protocol::on_receive_request!())
        .connect_with(ByteStreams::new(stdin.compat_write(), stdout.compat()), async move |cx: ConnectionTo<Agent>| {
            let mut initialized = timeout(Duration::from_secs(30), cx.send_request(InitializeRequest::new(ProtocolVersion::V1)).block_task()).await
                .map_err(|_| agent_client_protocol::Error::internal_error())??;
            if initialized.protocol_version != ProtocolVersion::V1 { return Err(agent_client_protocol::Error::invalid_request()); }
            initialized.auth_methods.retain(|x| matches!(x, AuthMethod::Agent(_)));
            let auth_methods: Vec<String> = initialized.auth_methods.iter().map(|x| x.id().to_string()).collect();
            emit(json!({"type":"initialized", "response":initialized}));
            let mut session = new_session(&cx, launch.cwd.clone(), &emit).await;
            type PromptFuture = Pin<Box<dyn Future<Output = agent_client_protocol::Result<PromptResponse>> + Send>>;
            let mut prompt: Option<PromptFuture> = None;
            let mut cancel_deadline: Option<Instant> = None;
            loop {
                tokio::select! {
                    result = async { match &mut prompt { Some(p) => p.await, None => std::future::pending().await } } => {
                        prompt = None;
                        cancel_deadline = None;
                        command_pending.lock().unwrap().clear();
                        match result { Ok(response) => emit(json!({"type":"complete", "response":response})), Err(error) => emit(failure(error)) }
                        emit(json!({"type":"idle"}));
                    }
                    _ = async { match cancel_deadline { Some(deadline) => tokio::time::sleep_until(deadline).await, None => std::future::pending().await } } => {
                        return Err(agent_client_protocol::Error::internal_error());
                    }
                    command = commands.recv() => {
                        let Some(command) = command else { break; };
                        match command {
                            Command::Prompt { text } => {
                                if prompt.is_some() || text.trim().is_empty() || text.len() > 64 * 1024 {
                                    emit(json!({"type":"error", "message":"진행 중인 작업을 마치고 64 KiB 이하의 메시지를 입력하세요."})); continue;
                                }
                                let Some(id) = session.clone() else { emit(json!({"type":"error", "message":"에이전트에 먼저 로그인하세요."})); continue; };
                                command_pending.lock().unwrap().session = Some(id.clone());
                                prompt = Some(Box::pin(cx.send_request(PromptRequest::new(id, vec![ContentBlock::Text(TextContent::new(text))])).block_task()));
                                emit(json!({"type":"working"}));
                            }
                            Command::Cancel => {
                                if let Some(id) = session.clone().filter(|_| prompt.is_some()) {
                                    command_pending.lock().unwrap().clear();
                                    cx.send_notification(CancelNotification::new(id))?;
                                    cancel_deadline.get_or_insert(Instant::now() + Duration::from_secs(15));
                                    emit(json!({"type":"cancelling"}));
                                }
                            }
                            Command::Permission { id, option } => {
                                let mut permissions = command_pending.lock().unwrap();
                                if let Some(request) = permissions.requests.get(&id) {
                                    if option.as_ref().is_some_and(|x| !request.options.contains(x)) {
                                        emit(json!({"type":"error", "message":"유효하지 않은 승인 선택입니다."})); continue;
                                    }
                                    if let Some(request) = permissions.requests.remove(&id) { let _ = request.reply.send(option); }
                                } else { emit(json!({"type":"error", "message":"이미 끝났거나 만료된 승인 요청입니다."})); }
                            }
                            Command::Authenticate { method } => {
                                if prompt.is_some() || session.is_some() || !auth_methods.contains(&method) { continue; }
                                emit(json!({"type":"authenticating"}));
                                match timeout(Duration::from_secs(120), cx.send_request(AuthenticateRequest::new(method)).block_task()).await {
                                    Ok(Ok(_)) => { session = new_session(&cx, launch.cwd.clone(), &emit).await; }
                                    Ok(Err(error)) => emit(failure(error)),
                                    Err(_) => { emit(json!({"type":"error", "message":"로그인 시간이 초과됐습니다. 다시 연결하세요."})); break; }
                                }
                                emit(json!({"type":"idle"}));
                            }
                            Command::Mode { mode } => {
                                if prompt.is_some() { continue; }
                                if let Some(id) = session.clone() {
                                    match timeout(Duration::from_secs(15), cx.send_request(SetSessionModeRequest::new(id, mode.clone())).block_task()).await {
                                        Ok(Ok(_)) => emit(json!({"type":"mode", "mode":mode})),
                                        Ok(Err(error)) => emit(failure(error)),
                                        Err(_) => break,
                                    }
                                }
                            }
                        }
                    }
                }
            }
            Ok(())
        });
    let drain = async {
        let _ = tokio::io::copy(&mut stderr, &mut tokio::io::sink()).await;
        std::future::pending::<()>().await;
    };
    let result = tokio::select! {
        biased;
        _ = stop.wait_for(|stopped| *stopped) => Ok(()),
        result = connection => result.map_err(|_| "에이전트 연결이 종료됐습니다. 작업 파일을 확인한 뒤 다시 연결하세요.".to_owned()),
        result = child.wait() => Err(format!("에이전트 프로세스가 종료됐습니다 ({}).", result.map(|x| x.to_string()).unwrap_or_else(|_| "상태 확인 실패".into()))),
        _ = drain => unreachable!(),
    };
    pending.lock().unwrap().clear();
    let _ = child.start_kill();
    let _ = timeout(Duration::from_secs(3), child.wait()).await;
    result
}
