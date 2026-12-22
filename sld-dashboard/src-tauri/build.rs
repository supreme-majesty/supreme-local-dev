fn main() {
  tauri_build::try_build(
    tauri_build::Attributes::new().app_manifest(
      tauri_build::AppManifest::new().commands(&[
        "desktop_docker_status",
        "desktop_fetch_token",
        "desktop_start_sld",
      ]),
    ),
  )
  .expect("failed to run tauri-build");
}
