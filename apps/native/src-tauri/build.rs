fn main() {
    let app = tauri_build::AppManifest::new().commands(&[
        "platform",
        "cloud_request",
        "clear_cloud_session",
        "launch_defaults",
        "connect_agent",
        "agent_command",
        "disconnect_agent",
    ]);
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(app))
        .expect("Tauri build failed");
}
