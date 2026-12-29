use serde::Serialize;
use std::path::PathBuf;
use std::process::{Command, Output, Stdio};
use std::time::{Duration, Instant};

#[derive(Debug, Serialize)]
pub struct DesktopDockerStatus {
  pub docker_installed: bool,
  pub docker_running: bool,
  pub container_name: Option<String>,
  pub container_running: bool,
  pub default_workspace: String,
  pub error: Option<String>,
}

fn ensure_trusted_origin(window: &tauri::WebviewWindow) -> Result<(), String> {
  let url = window
    .url()
    .map_err(|e| format!("unable to verify window URL: {e}"))?;
  let scheme = url.scheme();
  let host = url.host_str().unwrap_or("");
  let port = url.port();
  let is_local_host = host == "127.0.0.1" || host == "localhost" || host == "[::1]";
  let trusted = scheme == "tauri"
    || host == "tauri.localhost"
    || ((scheme == "http" || scheme == "https") && is_local_host && port == Some(2025));
  if !trusted {
    return Err(format!("desktop command blocked on untrusted origin: {url}"));
  }
  Ok(())
}

fn docker_candidates() -> Vec<String> {
  let mut list = vec!["docker".to_string()];

  #[cfg(target_os = "windows")]
  {
    if let Ok(pf) = std::env::var("ProgramFiles") {
      let p = PathBuf::from(pf)
        .join("Docker")
        .join("Docker")
        .join("resources")
        .join("bin")
        .join("docker.exe");
      if p.is_file() {
        list.push(p.to_string_lossy().to_string());
      }
    }
    let fallback = PathBuf::from(r"C:\Program Files\Docker\Docker\resources\bin\docker.exe");
    if fallback.is_file() {
      let s = fallback.to_string_lossy().to_string();
      if !list.contains(&s) {
        list.push(s);
      }
    }
  }

  #[cfg(not(target_os = "windows"))]
  {
    let mut paths: Vec<PathBuf> = vec![
      PathBuf::from("/usr/local/bin/docker"),
      PathBuf::from("/opt/homebrew/bin/docker"),
      PathBuf::from("/Applications/Docker.app/Contents/Resources/bin/docker"),
      PathBuf::from("/usr/bin/docker"),
      PathBuf::from("/snap/bin/docker"),
    ];
    if let Ok(home) = std::env::var("HOME") {
      paths.push(PathBuf::from(&home).join(".docker/bin/docker"));
      paths.push(PathBuf::from(&home).join(".orbstack/bin/docker"));
      paths.push(PathBuf::from(&home).join(".rd/bin/docker"));
    }
    for p in paths {
      if p.is_file() {
        let s = p.to_string_lossy().to_string();
        if !list.contains(&s) {
          list.push(s);
        }
      }
    }
  }

  list
}

fn run_docker_timeout(args: &[&str], timeout: Duration) -> Result<Output, std::io::Error> {
  let mut last_err: Option<std::io::Error> = None;
  for bin in docker_candidates() {
    let mut cmd = Command::new(&bin);
    cmd
      .args(args)
      .stdin(Stdio::null())
      .stdout(Stdio::piped())
      .stderr(Stdio::piped());

    #[cfg(target_os = "windows")]
    {
      use std::os::windows::process::CommandExt;
      const CREATE_NO_WINDOW: u32 = 0x0800_0000;
      cmd.creation_flags(CREATE_NO_WINDOW);
    }

    match cmd.spawn() {
      Ok(mut child) => {
        let deadline = Instant::now() + timeout;
        loop {
          match child.try_wait() {
            Ok(Some(_)) => return child.wait_with_output(),
            Ok(None) => {
              if Instant::now() >= deadline {
                let _ = child.kill();
                let _ = child.wait();
                return Err(std::io::Error::new(
                  std::io::ErrorKind::TimedOut,
                  format!("docker {} timed out after {}s", args.first().copied().unwrap_or(""), timeout.as_secs()),
                ));
              }
              std::thread::sleep(Duration::from_millis(50));
            }
            Err(err) => return Err(err),
          }
        }
      }
      Err(err) if err.kind() == std::io::ErrorKind::NotFound => {
        last_err = Some(err);
        continue;
      }
      Err(err) => return Err(err),
    }
  }
  Err(last_err.unwrap_or_else(|| {
    std::io::Error::new(std::io::ErrorKind::NotFound, "docker CLI not found")
  }))
}

fn run_docker(args: &[&str]) -> Result<Output, std::io::Error> {
  run_docker_timeout(args, Duration::from_secs(20))
}

fn is_valid_container_name(name: &str) -> bool {
  !name.is_empty()
    && !name.starts_with('-')
    && name.len() <= 128
    && name
      .chars()
      .all(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '.' | '-'))
}

fn is_sld_control_plane(name: &str, image: &str, ports: &str) -> bool {
  let name_lc = name.to_ascii_lowercase();
  if name_lc == "sld" || name_lc == "sld-app-1" || name_lc.ends_with("-sld-1") {
    return true;
  }
  if ports.contains("->2025/tcp") {
    return true;
  }
  let img_no_tag = image
    .split('@')
    .next()
    .unwrap_or(image)
    .split(':')
    .next()
    .unwrap_or(image)
    .to_ascii_lowercase();
  let repo_tail = img_no_tag.rsplit('/').next().unwrap_or(&img_no_tag);
  repo_tail == "sld" || repo_tail == "sld-app"
}

fn verify_is_sld_container(name: &str) -> Result<bool, String> {
  let out = run_docker(&[
    "inspect",
    "--format",
    "{{.Name}}\t{{.Config.Image}}",
    name,
  ])
  .map_err(|e| format!("failed to inspect Docker container '{name}': {e}"))?;
  if !out.status.success() {
    return Ok(false);
  }
  let line = String::from_utf8_lossy(&out.stdout);
  let mut parts = line.trim().split('\t');
  let cname = parts.next().unwrap_or("").trim_start_matches('/');
  let image = parts.next().unwrap_or("");
  Ok(is_sld_control_plane(cname, image, ""))
}

fn find_sld_container() -> Result<Option<(String, bool)>, String> {
  let out = run_docker(&[
    "ps",
    "-a",
    "--format",
    "{{.Names}}\t{{.Image}}\t{{.State}}\t{{.Ports}}",
  ])
  .map_err(|e| format!("failed to list Docker containers: {e}"))?;

  if !out.status.success() {
    let stderr = String::from_utf8_lossy(&out.stderr).trim().to_string();
    return Err(if stderr.is_empty() {
      "docker ps failed".to_string()
    } else {
      stderr
    });
  }

  let stdout = String::from_utf8_lossy(&out.stdout);
  let mut stopped_match: Option<String> = None;

  for line in stdout.lines() {
    let parts: Vec<&str> = line.split('\t').collect();
    if parts.len() < 3 {
      continue;
    }
    let name = parts[0].trim();
    let image = parts[1].trim();
    let state = parts[2].trim();
    let ports = parts.get(3).copied().unwrap_or("").trim();

    if !is_sld_control_plane(name, image, ports) {
      continue;
    }
    if state.eq_ignore_ascii_case("running") {
      return Ok(Some((name.to_string(), true)));
    }
    if stopped_match.is_none() {
      stopped_match = Some(name.to_string());
    }
  }

  Ok(stopped_match.map(|name| (name, false)))
}

fn default_workspace_dir() -> String {
  let home = std::env::var("USERPROFILE")
    .or_else(|_| std::env::var("HOME"))
    .unwrap_or_else(|_| ".".to_string());
  let base = PathBuf::from(&home);
  let candidates = [
    base.join("Documents").join("Development"),
    base.join("Projects"),
    base.join("Development"),
    base.join("Code"),
  ];
  for c in &candidates {
    if c.is_dir() {
      return c.to_string_lossy().to_string();
    }
  }
  base.join("Projects").to_string_lossy().to_string()
}

fn extract_admin_token_env(container: &str) -> Option<String> {
  let out = run_docker(&[
    "inspect",
    "--format",
    "{{range .Config.Env}}{{println .}}{{end}}",
    container,
  ])
  .ok()?;
  if !out.status.success() {
    return None;
  }
  let stdout = String::from_utf8_lossy(&out.stdout);
  for line in stdout.lines() {
    if let Some(val) = line.strip_prefix("SLD_ADMIN_TOKEN=") {
      let trimmed = val.trim();
      if !trimmed.is_empty() {
        return Some(trimmed.to_string());
      }
    }
  }
  None
}

#[tauri::command]
async fn desktop_docker_status(
  window: tauri::WebviewWindow,
) -> Result<DesktopDockerStatus, String> {
  ensure_trusted_origin(&window)?;

  tauri::async_runtime::spawn_blocking(move || {
    let default_workspace = default_workspace_dir();
    match run_docker(&["info", "--format", "{{.ServerVersion}}"]) {
      Err(err) if err.kind() == std::io::ErrorKind::NotFound => Ok(DesktopDockerStatus {
        docker_installed: false,
        docker_running: false,
        container_name: None,
        container_running: false,
        default_workspace,
        error: Some("Docker CLI was not found on this machine.".to_string()),
      }),
      Err(err) => Ok(DesktopDockerStatus {
        docker_installed: true,
        docker_running: false,
        container_name: None,
        container_running: false,
        default_workspace,
        error: Some(format!("Unable to invoke Docker: {err}")),
      }),
      Ok(out) if !out.status.success() => {
        let stderr = String::from_utf8_lossy(&out.stderr).trim().to_string();
        Ok(DesktopDockerStatus {
          docker_installed: true,
          docker_running: false,
          container_name: None,
          container_running: false,
          default_workspace,
          error: Some(if stderr.is_empty() {
            "Docker daemon is not running.".to_string()
          } else {
            stderr
          }),
        })
      }
      Ok(_) => match find_sld_container() {
        Ok(Some((name, running))) => Ok(DesktopDockerStatus {
          docker_installed: true,
          docker_running: true,
          container_name: Some(name),
          container_running: running,
          default_workspace,
          error: None,
        }),
        Ok(None) => Ok(DesktopDockerStatus {
          docker_installed: true,
          docker_running: true,
          container_name: None,
          container_running: false,
          default_workspace,
          error: None,
        }),
        Err(err) => Ok(DesktopDockerStatus {
          docker_installed: true,
          docker_running: true,
          container_name: None,
          container_running: false,
          default_workspace,
          error: Some(err),
        }),
      },
    }
  })
  .await
  .map_err(|e| format!("background task failed: {e}"))?
}

#[tauri::command]
async fn desktop_fetch_token(
  window: tauri::WebviewWindow,
  container_name: Option<String>,
) -> Result<String, String> {
  ensure_trusted_origin(&window)?;

  let requested = container_name
    .map(|s| s.trim().to_string())
    .filter(|s| !s.is_empty());
  if let Some(ref name) = requested {
    if !is_valid_container_name(name) {
      return Err("invalid container name".to_string());
    }
  }

  tauri::async_runtime::spawn_blocking(move || {
    let target = match requested {
      Some(name) => {
        if verify_is_sld_container(&name)? {
          name
        } else {
          match find_sld_container()? {
            Some((detected, true)) => detected,
            _ => return Err(format!("Container '{name}' is not a running SLD control plane.")),
          }
        }
      }
      None => match find_sld_container()? {
        Some((name, true)) => name,
        Some((name, false)) => {
          return Err(format!("SLD container '{name}' is stopped."));
        }
        None => {
          return Err("No running SLD Docker container was found.".to_string());
        }
      },
    };

    // 1. Prefer a non-rotating one-time desktop login ticket so CLI/MCP bearer
    //    tokens in auth.json are never invalidated on desktop sign-in.
    if let Ok(out) = run_docker(&["exec", &target, "sld", "desktop-ticket"]) {
      if out.status.success() {
        let stdout = String::from_utf8_lossy(&out.stdout);
        for line in stdout.lines() {
          if let Some(rest) = line.trim().strip_prefix("Desktop ticket:") {
            let ticket = rest.trim();
            if !ticket.is_empty() {
              return Ok(ticket.to_string());
            }
          }
        }
      }
    }

    // 2. Fall back to SLD_ADMIN_TOKEN env var if configured.
    if let Some(env_token) = extract_admin_token_env(&target) {
      return Ok(env_token);
    }

    // 3. Backwards-compatible fallback for older SLD containers without desktop-ticket.
    let out = run_docker(&["exec", &target, "sld", "token"])
      .map_err(|e| format!("failed to run docker exec: {e}"))?;
    if !out.status.success() {
      let stderr = String::from_utf8_lossy(&out.stderr).trim().to_string();
      return Err(if stderr.is_empty() {
        format!("docker exec {target} sld token failed")
      } else {
        stderr
      });
    }

    let stdout = String::from_utf8_lossy(&out.stdout);
    for line in stdout.lines() {
      if let Some(rest) = line.trim().strip_prefix("Admin token:") {
        let token = rest.trim();
        if !token.is_empty() {
          return Ok(token.to_string());
        }
      }
    }

    Err("Could not parse admin token from `sld token` output.".to_string())
  })
  .await
  .map_err(|e| format!("background task failed: {e}"))?
}

#[tauri::command]
async fn desktop_start_sld(
  window: tauri::WebviewWindow,
  workspace_path: Option<String>,
) -> Result<String, String> {
  ensure_trusted_origin(&window)?;

  tauri::async_runtime::spawn_blocking(move || {
    if let Some((name, running)) = find_sld_container()? {
      if running {
        return Ok(name);
      }
      let out = run_docker(&["start", &name])
        .map_err(|e| format!("failed to start container '{name}': {e}"))?;
      if !out.status.success() {
        let stderr = String::from_utf8_lossy(&out.stderr).trim().to_string();
        return Err(if stderr.is_empty() {
          format!("failed to start container '{name}'")
        } else {
          stderr
        });
      }
      return Ok(name);
    }

    let ws = workspace_path
      .map(|s| s.trim().to_string())
      .filter(|s| !s.is_empty())
      .unwrap_or_else(default_workspace_dir);

    std::fs::create_dir_all(&ws)
      .map_err(|e| format!("could not create workspace directory '{ws}': {e}"))?;

    let group_add: String = {
      #[cfg(target_os = "linux")]
      {
        use std::os::unix::fs::MetadataExt;
        std::fs::metadata("/var/run/docker.sock")
          .map(|m| m.gid().to_string())
          .unwrap_or_else(|_| "0".to_string())
      }
      #[cfg(not(target_os = "linux"))]
      {
        "0".to_string()
      }
    };

    let workspace_mount = format!("{ws}:/workspace");
    let args = vec![
      "run",
      "-d",
      "--init",
      "--name",
      "sld",
      "--restart",
      "unless-stopped",
      "--security-opt",
      "no-new-privileges:true",
      "--add-host=host.docker.internal:host-gateway",
      "-p",
      "127.0.0.1:2025:2025",
      "-v",
      "/var/run/docker.sock:/var/run/docker.sock",
      "--group-add",
      &group_add,
      "-v",
      "sld-data:/home/sld/.sld",
      "-v",
      &workspace_mount,
      "insightifytech/sld:latest",
    ];

    let out = run_docker_timeout(&args, Duration::from_secs(180))
      .map_err(|e| format!("failed to launch SLD container: {e}"))?;
    if !out.status.success() {
      let stderr = String::from_utf8_lossy(&out.stderr).trim().to_string();
      return Err(if stderr.is_empty() {
        "docker run failed".to_string()
      } else {
        stderr
      });
    }

    Ok("sld".to_string())
  })
  .await
  .map_err(|e| format!("background task failed: {e}"))?
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
  tauri::Builder::default()
    .setup(|app| {
      if cfg!(debug_assertions) {
        app.handle().plugin(
          tauri_plugin_log::Builder::default()
            .level(log::LevelFilter::Info)
            .build(),
        )?;
      }
      Ok(())
    })
    .invoke_handler(tauri::generate_handler![
      desktop_docker_status,
      desktop_fetch_token,
      desktop_start_sld,
    ])
    .run(tauri::generate_context!())
    .expect("error while running tauri application");
}
