mod bundle;
mod resolve;
mod scan;
mod skills;

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![scan::detect_agents, scan::local_facts, scan::run_scan, skills::skill_inventory, resolve::resolve_skill_sources, bundle::collect_bundle])
        .run(tauri::generate_context!())
        .expect("error while running tauri application");
}
