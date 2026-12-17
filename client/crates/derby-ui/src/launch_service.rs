//! Local discovery and service commands. Only called by the launch worker.
use derby_hosts::{
    LocalProbe, PlacesStore, default_local_socket, local_installed, probe_default_local,
    probe_local,
};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    env, fs,
    io::{self, Read},
    path::{Path, PathBuf},
    process::{Command, Stdio},
    sync::mpsc,
    thread,
    time::{Duration, Instant},
};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Task {
    Check,
    Install,
    Start,
    Update,
}

pub(super) const MISSING: &str = "Could not find derbyd. Set DERBY_DERYBD to its path, place derbyd beside Derby, or add it to PATH.";

pub(super) struct Local {
    pub probe: LocalProbe,
    #[cfg_attr(target_os = "ios", allow(dead_code))]
    pub missing_binary: bool,
    pub update_available: bool,
    pub error: Option<String>,
}

struct Configured {
    socket: PathBuf,
    config_root: Option<PathBuf>,
}

fn config_path() -> Option<PathBuf> {
    Some(
        PlacesStore::user()?
            .path()
            .with_file_name("local-service.json"),
    )
}

fn configured() -> Option<Configured> {
    let config: Value = serde_json::from_slice(&fs::read(config_path()?).ok()?).ok()?;
    let socket = PathBuf::from(config["service"]["local_socket"].as_str()?);
    if !socket.is_absolute() {
        return None;
    }
    let config_root = config["roots"]["config_root"]
        .as_str()
        .map(PathBuf::from)
        .filter(|p| p.is_absolute());
    Some(Configured {
        socket,
        config_root,
    })
}

#[cfg(not(target_os = "ios"))]
pub(super) fn local_socket() -> Option<PathBuf> {
    configured()
        .map(|c| c.socket)
        .or_else(|| default_local_socket().ok())
}

fn probe_local_service(socket: Option<PathBuf>) -> LocalProbe {
    let configured = configured();
    let target = socket.or_else(|| configured.as_ref().map(|c| c.socket.clone()));
    let mut probe = target
        .as_deref()
        .map_or_else(probe_default_local, probe_local);
    if let Some(config) = configured
        && let Some(root) = config.config_root
    {
        probe.installed |= installed_in(&root);
    }
    probe
}

fn installed_in(root: &Path) -> bool {
    let binary = root.join("service-v2/derbyd");
    fs::symlink_metadata(&binary).is_ok_and(|meta| meta.is_file())
}

pub(super) fn work(task: Task, socket: Option<PathBuf>) -> Local {
    let error = if task == Task::Check {
        None
    } else {
        start(task).err()
    };
    let started = Instant::now();
    let deadline = started + Duration::from_secs(30);
    // A service that was just restarted (for example by the desktop launcher)
    // may take a moment to listen; let an installed service settle before
    // asking the chooser to intervene.
    let check_grace = started + Duration::from_secs(2);
    loop {
        let probe = probe_local_service(socket.clone());
        if probe.running || error.is_some() {
            return done(probe, error, false);
        }
        if task == Task::Check {
            if !probe.installed || Instant::now() >= check_grace {
                let missing_binary = !probe.installed && binary().is_none();
                return done(probe, None, missing_binary);
            }
        } else if Instant::now() >= deadline {
            return done(
                probe,
                Some("Derby did not become ready within 30 seconds.".into()),
                false,
            );
        }
        thread::sleep(Duration::from_millis(100));
    }
}

fn done(probe: LocalProbe, error: Option<String>, missing_binary: bool) -> Local {
    let update_available = probe.installed && update_available();
    Local {
        probe,
        error,
        missing_binary,
        update_available,
    }
}

fn packaged_binary() -> Option<PathBuf> {
    env::var_os("DERBY_DERYBD")
        .map(PathBuf::from)
        .into_iter()
        .chain(env::current_exe().ok().map(|p| p.with_file_name("derbyd")))
        .find(|p| {
            p.metadata().is_ok_and(|m| {
                m.is_file()
                    && (!cfg!(unix) || {
                        #[cfg(unix)]
                        {
                            use std::os::unix::fs::PermissionsExt;
                            m.permissions().mode() & 0o111 != 0
                        }
                        #[cfg(not(unix))]
                        {
                            true
                        }
                    })
            })
        })
}

fn file_digest(path: &Path) -> Option<[u8; 32]> {
    let mut file = fs::File::open(path).ok()?;
    let mut hash = Sha256::new();
    let mut buffer = [0u8; 8192];
    loop {
        let read = file.read(&mut buffer).ok()?;
        if read == 0 {
            break;
        }
        hash.update(&buffer[..read]);
    }
    Some(hash.finalize().into())
}

fn binaries_differ(bundled: &Path, managed: &Path) -> bool {
    if let (Ok(a), Ok(b)) = (bundled.canonicalize(), managed.canonicalize())
        && a == b
    {
        return false;
    }
    match (file_digest(bundled), file_digest(managed)) {
        (Some(a), Some(b)) => a != b,
        _ => false,
    }
}

fn update_available() -> bool {
    let Some(bundled) = packaged_binary() else {
        return false;
    };
    let Some(home) = env::home_dir().filter(|p| p.is_absolute()) else {
        return false;
    };
    let managed = managed_binary(
        &home,
        configured().as_ref(),
        env::var_os("DERBY_CONFIG_ROOT").map(PathBuf::from),
    );
    managed.is_file() && binaries_differ(&bundled, &managed)
}

fn binary() -> Option<PathBuf> {
    env::var_os("DERBY_DERYBD")
        .map(PathBuf::from)
        .into_iter()
        .chain(env::current_exe().ok().map(|p| p.with_file_name("derbyd")))
        .chain(
            env::split_paths(&env::var_os("PATH").unwrap_or_default())
                .filter(|p| p.is_absolute())
                .map(|p| p.join("derbyd")),
        )
        .filter_map(|p| p.canonicalize().ok())
        .find(|p| {
            let Ok(m) = p.metadata() else { return false };
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                if m.permissions().mode() & 0o111 == 0 {
                    return false;
                }
            }
            m.is_file()
        })
}

fn start(task: Task) -> Result<(), String> {
    let home = env::home_dir()
        .filter(|p| p.is_absolute())
        .ok_or("No home directory")?;
    let config = PlacesStore::user()
        .ok_or("No config directory")?
        .path()
        .with_file_name("local-service.json");
    let configured = configured();
    let bin = binary()
        .or_else(|| {
            if task != Task::Start || (!local_installed() && !managed_installed(&config)) {
                return None;
            }
            Some(managed_binary(
                &home,
                configured.as_ref(),
                env::var_os("DERBY_CONFIG_ROOT").map(PathBuf::from),
            ))
        })
        .ok_or(MISSING)?;
    let socket = match configured {
        Some(c) => c.socket,
        None => default_local_socket().map_err(|e| e.to_string())?,
    };
    service(task, &home, &config, &socket, &bin, run)
}

fn service(
    task: Task,
    home: &Path,
    config: &Path,
    socket: &Path,
    bin: &Path,
    mut command: impl FnMut(&mut Command, Duration) -> Result<Vec<u8>, String>,
) -> Result<(), String> {
    let version = command(Command::new(bin).arg("version"), Duration::from_secs(10))?;
    let has_peer_api_server = serde_json::from_slice::<Value>(&version)
        .ok()
        .and_then(|v| v["has_peer_api_server"].as_bool())
        .ok_or("Cannot verify the derbyd PeerAPI guard.")?;
    if has_peer_api_server {
        return Err(
            "This derbyd includes the PeerAPI server. Use a build with ts_omit_peerapiserver."
                .into(),
        );
    }
    prepare(home, config, socket).map_err(|e| format!("{}: {e}", config.display()))?;
    let installed = managed_installed(config);
    let runtime = home.join(".run");
    if socket.starts_with(&runtime) && !runtime.exists() {
        private_dir(&runtime).map_err(|e| format!("{}: {e}", runtime.display()))?;
    }
    let mut cmd = Command::new(bin);
    cmd.arg("--home")
        .arg(home)
        .arg("--config")
        .arg(config)
        .arg("service");
    if task == Task::Update && !installed {
        return Err("Derby is not installed on this computer".into());
    }
    if task == Task::Update || task == Task::Install || (task == Task::Start && installed) {
        if installed {
            cmd.args(["update", "--binary"]).arg(bin);
        } else {
            cmd.args(["install", "--binary"]).arg(bin);
        }
    } else {
        cmd.arg("restart");
    }
    command(&mut cmd, Duration::from_secs(120))?;
    Ok(())
}

fn private_dir(dir: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    #[cfg(unix)]
    {
        use std::os::unix::fs::DirBuilderExt;
        builder.mode(0o700);
    }
    builder.recursive(true).create(dir)?;
    if !fs::symlink_metadata(dir)?.is_dir() {
        return Err(io::Error::other("expected a private directory"));
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(dir, fs::Permissions::from_mode(0o700))?;
    }
    Ok(())
}

fn managed_binary(
    home: &Path,
    configured: Option<&Configured>,
    override_root: Option<PathBuf>,
) -> PathBuf {
    let root = configured
        .and_then(|c| c.config_root.clone())
        .or_else(|| override_root.filter(|p| p.is_absolute()))
        .unwrap_or_else(|| home.join(".derby-v2/config"));
    root.join("service-v2/derbyd")
}

fn managed_installed(config: &Path) -> bool {
    fs::read(config)
        .ok()
        .and_then(|bytes| serde_json::from_slice::<Value>(&bytes).ok())
        .and_then(|config| config["roots"]["config_root"].as_str().map(PathBuf::from))
        .is_some_and(|root| root.join("service-v2/derbyd").is_file())
}

fn local_roots(home: &Path) -> Value {
    let base = home.join(".derby-v2");
    json!({
        "config_root": base.join("config"),
        "state_root": base.join("state"),
        "backup_root": base.join("backups"),
        "cache_root": base.join("cache"),
        "log_root": base.join("log"),
    })
}

fn canonical_socket(path: &Path) -> PathBuf {
    let mut tail = Vec::new();
    let mut current = path;
    while !current.exists() {
        if let Some(name) = current.file_name() {
            tail.push(name.to_os_string());
        }
        match current.parent() {
            Some(parent) => current = parent,
            None => return path.to_path_buf(),
        }
    }
    let mut resolved = fs::canonicalize(current).unwrap_or_else(|_| current.to_path_buf());
    for part in tail.into_iter().rev() {
        resolved.push(part);
    }
    resolved
}

fn write_config(dir: &Path, path: &Path, config: &Value, replace: bool) -> io::Result<()> {
    let mut temp = tempfile::NamedTempFile::new_in(dir)?;
    serde_json::to_writer_pretty(&mut temp, config)?;
    temp.as_file().sync_all()?;
    if replace {
        temp.persist(path).map(|_| ()).map_err(|e| e.error)
    } else {
        temp.persist_noclobber(path)
            .map(|_| ())
            .map_err(|e| e.error)
    }
}

fn prepare(home: &Path, path: &Path, socket: &Path) -> io::Result<()> {
    let dir = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    private_dir(dir)?;
    private_dir(&home.join(".derby-v2"))?;
    match fs::symlink_metadata(path) {
        Ok(meta) => {
            if !meta.is_file() {
                return Err(io::Error::other("expected a regular file"));
            }
            let mut existing: Value = serde_json::from_slice(&fs::read(path)?)?;
            let current = existing["service"]["local_socket"].as_str();
            if current.is_none_or(|s| canonical_socket(Path::new(s)) != canonical_socket(socket)) {
                return Err(io::Error::other(
                    "different local socket; config left unchanged",
                ));
            }
            let missing_roots = existing.get("roots").is_none();
            let outdated = current != Some(&socket.to_string_lossy());
            if missing_roots || outdated {
                existing["service"]["local_socket"] = json!(socket);
                if missing_roots {
                    existing["roots"] = local_roots(home);
                }
                write_config(dir, path, &existing, true)?;
            }
            Ok(())
        }
        Err(e) if e.kind() == io::ErrorKind::NotFound => {
            let mut config: Value = serde_json::from_str(include_str!(
                "../../../../contracts/fixtures/config/valid/defaults.json"
            ))?;
            config["service"] = json!({"local_socket": socket});
            config["roots"] = local_roots(home);
            write_config(dir, path, &config, false)
        }
        Err(e) => Err(e),
    }
}

// Keep draining after the cap so a noisy command can't block on either pipe.
fn capture(mut stream: impl Read + Send + 'static) -> mpsc::Receiver<io::Result<Vec<u8>>> {
    let (tx, rx) = mpsc::channel();
    thread::spawn(move || {
        let mut bytes = Vec::new();
        let result = stream
            .by_ref()
            .take(8192)
            .read_to_end(&mut bytes)
            .and_then(|_| io::copy(&mut stream, &mut io::sink()))
            .map(|_| bytes);
        let _ = tx.send(result);
    });
    rx
}

fn run(cmd: &mut Command, timeout: Duration) -> Result<Vec<u8>, String> {
    let deadline = Instant::now() + timeout;
    let mut child = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| format!("Cannot run derbyd: {e}"))?;
    let stdout = capture(child.stdout.take().unwrap());
    let stderr = capture(child.stderr.take().unwrap());
    loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                let stream = if status.success() { stdout } else { stderr };
                let data = stream
                    .recv_timeout(deadline.saturating_duration_since(Instant::now()))
                    .map_err(|_| "Timed out reading derbyd output")?
                    .map_err(|e| e.to_string())?;
                if status.success() {
                    return Ok(data);
                }
                let message = String::from_utf8_lossy(&data);
                let excerpt: String = message
                    .lines()
                    .next()
                    .unwrap_or_default()
                    .chars()
                    .filter(|c| !c.is_control())
                    .take(240)
                    .collect();
                return Err(format!("derbyd failed ({status}): {excerpt}"));
            }
            Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(40)),
            result => {
                let _ = child.kill();
                let _ = child.wait();
                return Err(result
                    .err()
                    .map_or_else(|| "derbyd timed out".into(), |e| e.to_string()));
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn install_and_restart_use_private_config_and_literal_arguments() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path();
        let config = home.join("config/local-service.json");
        let bin = home.join("a directory/derbyd");
        let socket = home.join("runtime/derbyd.sock");
        for task in [Task::Install, Task::Start] {
            let mut calls = vec![];
            service(task, home, &config, &socket, &bin, |cmd, _| {
                assert_eq!(cmd.get_program(), bin);
                calls.push(
                    cmd.get_args()
                        .map(|s| s.to_str().unwrap().to_owned())
                        .collect::<Vec<_>>(),
                );
                Ok(br#"{"has_peer_api_server":false}"#.to_vec())
            })
            .unwrap();
            let mut args = vec![
                "--home",
                home.to_str().unwrap(),
                "--config",
                config.to_str().unwrap(),
                "service",
            ];
            if task == Task::Install {
                args.extend(["install", "--binary", bin.to_str().unwrap()]);
            } else {
                args.push("restart");
            }
            assert_eq!(calls, [vec!["version"], args]);
        }
        let mut value: Value = serde_json::from_slice(&fs::read(&config).unwrap()).unwrap();
        assert_eq!(
            value.as_object_mut().unwrap().remove("service"),
            Some(json!({"local_socket": socket}))
        );
        assert_eq!(
            value.as_object_mut().unwrap().remove("roots"),
            Some(local_roots(home))
        );
        let template: Value = serde_json::from_str(include_str!(
            "../../../../contracts/fixtures/config/valid/defaults.json"
        ))
        .unwrap();
        assert_eq!(value, template);
        #[cfg(unix)]
        {
            use std::os::unix::fs::MetadataExt;
            assert_eq!(config.metadata().unwrap().mode() & 0o777, 0o600);
            assert_eq!(
                config.parent().unwrap().metadata().unwrap().mode() & 0o777,
                0o700
            );
        }
    }

    #[test]
    fn prepare_repairs_a_generated_config_missing_v2_roots() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path();
        let dir = home.join("config");
        fs::create_dir_all(&dir).unwrap();
        let config = dir.join("local-service.json");
        let socket = home.join("runtime/derbyd.sock");
        let template: Value = serde_json::from_str(include_str!(
            "../../../../contracts/fixtures/config/valid/defaults.json"
        ))
        .unwrap();
        let mut old = template.clone();
        old["service"] = json!({"local_socket": socket});
        fs::write(&config, serde_json::to_vec(&old).unwrap()).unwrap();
        prepare(home, &config, &socket).unwrap();
        let repaired: Value = serde_json::from_slice(&fs::read(&config).unwrap()).unwrap();
        assert_eq!(repaired["roots"], local_roots(home));
        assert_eq!(repaired["service"]["local_socket"], json!(socket));
    }

    #[test]
    fn installed_service_lookup_uses_prepared_roots() {
        let home = Path::new("/home/me");
        let configured = Configured {
            socket: "/run/derbyd.sock".into(),
            config_root: Some("/custom/config".into()),
        };
        assert_eq!(
            managed_binary(home, Some(&configured), Some("/env".into())),
            PathBuf::from("/custom/config/service-v2/derbyd")
        );
        assert_eq!(
            managed_binary(home, None, Some("/env".into())),
            PathBuf::from("/env/service-v2/derbyd")
        );
        assert_eq!(
            managed_binary(home, None, Some("relative".into())),
            PathBuf::from("/home/me/.derby-v2/config/service-v2/derbyd")
        );
    }

    #[test]
    fn starting_an_installed_service_updates_its_binary() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path();
        let config = home.join("config/local-service.json");
        fs::create_dir_all(config.parent().unwrap()).unwrap();
        let socket = home.join("runtime/derbyd.sock");
        let existing = json!({"service": {"local_socket": socket}, "roots": local_roots(home)});
        fs::write(&config, serde_json::to_vec(&existing).unwrap()).unwrap();
        let managed = home.join(".derby-v2/config/service-v2/derbyd");
        fs::create_dir_all(managed.parent().unwrap()).unwrap();
        fs::write(&managed, "").unwrap();
        let bin = home.join("local/derbyd");
        let mut calls = vec![];
        service(Task::Start, home, &config, &socket, &bin, |cmd, _| {
            calls.push(
                cmd.get_args()
                    .map(|s| s.to_str().unwrap().to_owned())
                    .collect::<Vec<_>>(),
            );
            Ok(br#"{"has_peer_api_server":false}"#.to_vec())
        })
        .unwrap();
        assert_eq!(calls.len(), 2);
        assert_eq!(
            calls[1],
            [
                "--home",
                home.to_str().unwrap(),
                "--config",
                config.to_str().unwrap(),
                "service",
                "update",
                "--binary",
                bin.to_str().unwrap(),
            ]
        );
    }

    #[test]
    fn updating_an_installed_service_replaces_its_binary() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path();
        let config = home.join("config/local-service.json");
        fs::create_dir_all(config.parent().unwrap()).unwrap();
        let socket = home.join("runtime/derbyd.sock");
        let existing = json!({"service": {"local_socket": socket}, "roots": local_roots(home)});
        fs::write(&config, serde_json::to_vec(&existing).unwrap()).unwrap();
        let managed = home.join(".derby-v2/config/service-v2/derbyd");
        fs::create_dir_all(managed.parent().unwrap()).unwrap();
        fs::write(&managed, "").unwrap();
        let bin = home.join("local/derbyd");
        let mut calls = vec![];
        service(Task::Update, home, &config, &socket, &bin, |cmd, _| {
            calls.push(
                cmd.get_args()
                    .map(|s| s.to_str().unwrap().to_owned())
                    .collect::<Vec<_>>(),
            );
            Ok(br#"{"has_peer_api_server":false}"#.to_vec())
        })
        .unwrap();
        assert_eq!(
            calls[1],
            [
                "--home",
                home.to_str().unwrap(),
                "--config",
                config.to_str().unwrap(),
                "service",
                "update",
                "--binary",
                bin.to_str().unwrap(),
            ]
        );
        fs::remove_file(&managed).unwrap();
        let error = service(Task::Update, home, &config, &socket, &bin, |_, _| {
            Ok(br#"{"has_peer_api_server":false}"#.to_vec())
        })
        .unwrap_err();
        assert!(error.contains("not installed"));
    }

    #[test]
    fn service_binary_comparison_ignores_identical_or_shared_paths() {
        let dir = tempfile::tempdir().unwrap();
        let a = dir.path().join("a");
        let b = dir.path().join("b");
        fs::write(&a, "first").unwrap();
        fs::write(&b, "first").unwrap();
        assert!(!binaries_differ(&a, &a));
        assert!(!binaries_differ(&a, &b));
        fs::write(&b, "second").unwrap();
        assert!(binaries_differ(&a, &b));
    }

    #[test]
    fn unguarded_binary_and_conflicting_config_stop_before_install() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        let config = root.join("local-service.json");
        let attempt = |version: &str| {
            service(
                Task::Install,
                root,
                &config,
                &root.join("socket"),
                &root.join("bin"),
                |cmd, _| {
                    assert!(cmd.get_args().eq(["version"]));
                    Ok(version.as_bytes().to_vec())
                },
            )
        };
        for version in [
            r#"{"has_peer_api_server":true}"#,
            "{}",
            "[false]",
            "not JSON",
        ] {
            assert!(attempt(version).unwrap_err().contains("PeerAPI"));
            assert!(!config.exists());
        }
        let existing = br#"{"service":{"local_socket":"/other"}}"#;
        fs::write(&config, existing).unwrap();
        assert!(
            attempt(r#"{"has_peer_api_server":false}"#)
                .unwrap_err()
                .contains(config.to_str().unwrap())
        );
        assert_eq!(fs::read(&config).unwrap(), existing);
    }
}
