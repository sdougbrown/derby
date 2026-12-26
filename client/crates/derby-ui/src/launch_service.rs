//! Local discovery and detached daemon startup. Only called by the launch worker.
use derby_hosts::LocalProbe;
#[cfg(target_os = "ios")]
use std::path::PathBuf;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Task {
    Check,
    Ensure,
    #[cfg(not(target_os = "ios"))]
    Restart,
}

#[cfg(not(target_os = "ios"))]
pub(super) const MISSING: &str = "Could not find derbyd. Set DERBY_DERBYD to its path, place derbyd beside Derby, or add it to PATH.";

pub(super) struct Local {
    pub probe: LocalProbe,
    #[cfg(not(target_os = "ios"))]
    pub missing_binary: bool,
    #[cfg(not(target_os = "ios"))]
    pub update_available: bool,
    pub error: Option<String>,
}

#[cfg(target_os = "ios")]
pub(super) fn work(_task: Task, _socket: Option<PathBuf>) -> Local {
    Local {
        probe: LocalProbe::default(),
        error: None,
    }
}

#[cfg(not(target_os = "ios"))]
pub(super) use desktop::{local_socket, work};

#[cfg(not(target_os = "ios"))]
mod desktop {
    use super::{Local, Task};
    use derby_hosts::{
        LocalProbe, PlacesStore, default_local_socket, probe_default_local, probe_local,
        terminate_process,
    };
    use serde_json::Value;
    use sha2::{Digest, Sha256};
    use std::{
        env,
        ffi::OsString,
        fs,
        io::{self, Read},
        path::{Path, PathBuf},
        process::{Child, Command, Stdio},
        sync::mpsc,
        thread,
        time::{Duration, Instant},
    };

    fn config_path_in(dir: &Path) -> Option<PathBuf> {
        ["config.json", "local-service.json"]
            .into_iter()
            .map(|name| dir.join(name))
            .find(|path| path.is_file())
    }

    fn config_path() -> Option<PathBuf> {
        let dir = PlacesStore::user()?.path().parent()?.to_path_buf();
        config_path_in(&dir)
    }

    fn configured_socket_in(dir: &Path) -> Option<PathBuf> {
        let config: Value = serde_json::from_slice(&fs::read(config_path_in(dir)?).ok()?).ok()?;
        let socket = PathBuf::from(config["service"]["local_socket"].as_str()?);
        socket.is_absolute().then_some(socket)
    }

    fn configured_socket() -> Option<PathBuf> {
        let dir = PlacesStore::user()?.path().parent()?.to_path_buf();
        configured_socket_in(&dir)
    }

    pub fn local_socket() -> Option<PathBuf> {
        configured_socket().or_else(|| default_local_socket().ok())
    }

    fn target_socket(socket: Option<PathBuf>) -> Option<PathBuf> {
        socket
            .or_else(configured_socket)
            .or_else(|| default_local_socket().ok())
    }

    fn probe_service(socket: Option<&Path>) -> LocalProbe {
        socket.map_or_else(probe_default_local, probe_local)
    }

    pub fn work(task: Task, socket: Option<PathBuf>) -> Local {
        let socket = target_socket(socket);
        match task {
            Task::Check => check(socket.as_deref()),
            Task::Ensure => ensure(socket.as_deref()),
            Task::Restart => restart(socket.as_deref()),
        }
    }

    fn check(socket: Option<&Path>) -> Local {
        local_from_probe(probe_service(socket))
    }

    fn local_from_probe(probe: LocalProbe) -> Local {
        let binary = binary();
        let update_available = local_update_available(&probe, binary.as_deref());
        let missing_binary = !probe.running && binary.is_none();
        Local {
            probe,
            missing_binary,
            update_available,
            error: None,
        }
    }

    fn failure(probe: LocalProbe, error: String) -> Local {
        let mut local = local_from_probe(probe);
        local.error = Some(error);
        local
    }

    fn ensure(socket: Option<&Path>) -> Local {
        let probe = probe_service(socket);
        if probe.running {
            return local_from_probe(probe);
        }
        let Some(socket) = socket.map(Path::to_path_buf) else {
            return failure(probe, "No local socket path available".into());
        };
        let Some(binary) = binary() else {
            let mut local = local_from_probe(probe);
            local.missing_binary = true;
            return local;
        };
        if let Err(error) = verify_binary(&binary) {
            return failure(probe, error);
        }
        let (mut child, log) = match spawn_detached(&binary, &socket) {
            Ok(spawned) => spawned,
            Err(error) => return failure(probe, error),
        };
        let (started, error) = wait_for_health(&socket, &mut child, &log);
        let mut local = local_from_probe(started);
        local.error = error;
        local
    }

    fn restart(socket: Option<&Path>) -> Local {
        let probe = probe_service(socket);
        if probe.running {
            let Some(pid) = probe.pid else {
                return failure(
                    probe,
                    "Cannot restart Derby: local discovery has no PID.".into(),
                );
            };
            if let Err(error) = terminate_process(pid) {
                return failure(probe, error);
            }
            let deadline = Instant::now() + Duration::from_secs(5);
            loop {
                let current = probe_service(socket);
                if !current.running {
                    break;
                }
                if Instant::now() >= deadline {
                    return failure(current, "Derby did not stop within 5 seconds.".into());
                }
                thread::sleep(Duration::from_millis(50));
            }
        }
        ensure(socket)
    }

    fn binary() -> Option<PathBuf> {
        binary_from(
            env::var_os("DERBY_DERBYD"),
            env::var_os("DERBY_DERYBD"),
            env::current_exe().ok().map(|p| p.with_file_name("derbyd")),
            env::var_os("PATH"),
        )
    }

    fn binary_from(
        derby: Option<OsString>,
        legacy: Option<OsString>,
        sibling: Option<PathBuf>,
        path: Option<OsString>,
    ) -> Option<PathBuf> {
        derby
            .map(PathBuf::from)
            .into_iter()
            .chain(legacy.map(PathBuf::from))
            .chain(sibling)
            .chain(
                env::split_paths(&path.unwrap_or_default())
                    .filter(|p| p.is_absolute())
                    .map(|p| p.join("derbyd")),
            )
            .filter_map(|p| p.canonicalize().ok())
            .find(|p| is_executable_file(p))
    }

    fn is_executable_file(path: &Path) -> bool {
        let Ok(meta) = path.metadata() else {
            return false;
        };
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            if meta.permissions().mode() & 0o111 == 0 {
                return false;
            }
        }
        meta.is_file()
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

    fn hex(bytes: &[u8]) -> String {
        bytes.iter().map(|byte| format!("{byte:02x}")).collect()
    }

    fn local_update_available(probe: &LocalProbe, binary: Option<&Path>) -> bool {
        if !probe.running {
            return false;
        }
        let Some(binary) = binary else {
            return false;
        };
        let Some(digest) = file_digest(binary) else {
            return false;
        };
        match probe.binary_sha256.as_deref() {
            Some(observed) => hex(&digest) != observed,
            None => match probe.binary_path.as_deref() {
                // Current daemons record binary_path even if self-hashing fails;
                // only flag an update when the bundled path differs.
                Some(observed_path) => observed_path != binary,
                // Legacy daemons omit both binary_path and binary_sha256.
                None => true,
            },
        }
    }

    fn check_version_guard(version: &[u8]) -> Result<(), String> {
        let has_peer_api_server = serde_json::from_slice::<Value>(version)
            .ok()
            .and_then(|v| v["has_peer_api_server"].as_bool())
            .ok_or("Cannot verify the derbyd PeerAPI guard.")?;
        if has_peer_api_server {
            return Err(
                "This derbyd includes the PeerAPI server. Use a build with ts_omit_peerapiserver."
                    .into(),
            );
        }
        Ok(())
    }

    fn verify_binary(bin: &Path) -> Result<(), String> {
        let version = run(Command::new(bin).arg("version"), Duration::from_secs(10))?;
        check_version_guard(&version)
    }

    fn spawn_command(bin: &Path, home: &Path, socket: &Path, config: Option<&Path>) -> Command {
        let mut command = Command::new(bin);
        command.arg("--home").arg(home);
        if let Some(config) = config {
            command.arg("--config").arg(config);
        }
        command.arg("serve").arg("--local-socket").arg(socket);
        command
    }

    fn open_log(path: &Path) -> io::Result<fs::File> {
        let mut options = fs::OpenOptions::new();
        options.create(true).append(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        let file = options.open(path)?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            file.set_permissions(fs::Permissions::from_mode(0o600))?;
        }
        Ok(file)
    }

    fn spawn_detached(bin: &Path, socket: &Path) -> Result<(Child, PathBuf), String> {
        let home = env::home_dir()
            .filter(|p| p.is_absolute())
            .ok_or("No home directory")?;
        let base = home.join(".derby-v2");
        private_dir(&base).map_err(|e| format!("{}: {e}", base.display()))?;
        let log_dir = base.join("log");
        private_dir(&log_dir).map_err(|e| format!("{}: {e}", log_dir.display()))?;
        let socket_parent = socket.parent().ok_or("Invalid local socket path")?;
        private_dir(socket_parent).map_err(|e| format!("{}: {e}", socket_parent.display()))?;
        let log_path = log_dir.join("derbyd-local.log");
        let log = open_log(&log_path).map_err(|e| format!("{}: {e}", log_path.display()))?;
        let stderr = log
            .try_clone()
            .map_err(|e| format!("{}: {e}", log_path.display()))?;
        let mut command = spawn_command(bin, &home, socket, config_path().as_deref());
        command
            .stdin(Stdio::null())
            .stdout(Stdio::from(log))
            .stderr(Stdio::from(stderr));
        #[cfg(unix)]
        {
            use std::os::unix::process::CommandExt;
            command.process_group(0);
        }
        let child = command
            .spawn()
            .map_err(|e| format!("Cannot start derbyd: {e}"))?;
        Ok((child, log_path))
    }

    fn wait_for_health(
        socket: &Path,
        child: &mut Child,
        log: &Path,
    ) -> (LocalProbe, Option<String>) {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let probe = probe_local(socket);
            if probe.running {
                return (probe, None);
            }
            if let Ok(Some(status)) = child.try_wait() {
                return (
                    probe,
                    Some(format!(
                        "derbyd exited before becoming ready ({status}). See {}",
                        log.display()
                    )),
                );
            }
            if Instant::now() >= deadline {
                return (
                    probe,
                    Some(format!(
                        "Derby did not become ready within 10 seconds. See {}",
                        log.display()
                    )),
                );
            }
            thread::sleep(Duration::from_millis(50));
        }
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
        use serde_json::json;

        #[cfg(unix)]
        fn executable(path: &Path) {
            use std::os::unix::fs::PermissionsExt;
            fs::write(path, "bin").unwrap();
            fs::set_permissions(path, fs::Permissions::from_mode(0o700)).unwrap();
        }

        #[test]
        fn binary_lookup_prefers_override_then_legacy_then_sibling_then_path() {
            let dir = tempfile::tempdir().unwrap();
            let override_bin = dir.path().join("override/derbyd");
            let legacy_bin = dir.path().join("legacy/derbyd");
            let sibling_bin = dir.path().join("sibling/derbyd");
            let path_bin = dir.path().join("path/derbyd");
            for bin in [&override_bin, &legacy_bin, &sibling_bin, &path_bin] {
                fs::create_dir_all(bin.parent().unwrap()).unwrap();
                executable(bin);
            }
            let canonical = |path: &Path| path.canonicalize().unwrap();
            let lookup = |derby: Option<OsString>,
                          legacy: Option<OsString>,
                          sibling: bool,
                          path: PathBuf| {
                binary_from(
                    derby,
                    legacy,
                    sibling.then(|| sibling_bin.clone()),
                    Some(OsString::from(path)),
                )
            };
            assert_eq!(
                lookup(
                    Some(override_bin.clone().into_os_string()),
                    Some(legacy_bin.clone().into_os_string()),
                    true,
                    dir.path().join("path"),
                ),
                Some(canonical(&override_bin))
            );
            assert_eq!(
                lookup(
                    None,
                    Some(legacy_bin.clone().into_os_string()),
                    true,
                    dir.path().join("path"),
                ),
                Some(canonical(&legacy_bin))
            );
            assert_eq!(
                lookup(None, None, true, dir.path().join("path")),
                Some(canonical(&sibling_bin))
            );
            assert_eq!(
                lookup(None, None, false, dir.path().join("path")),
                Some(canonical(&path_bin))
            );
            assert_eq!(
                binary_from(None, None, None, Some(OsString::from("relative/bin"))),
                None
            );
        }

        #[test]
        fn local_config_resolution_prefers_config_json_and_reads_socket() {
            let dir = tempfile::tempdir().unwrap();
            let socket = dir.path().join("run/derbyd.sock");
            assert_eq!(config_path_in(dir.path()), None);
            fs::write(
                dir.path().join("local-service.json"),
                json!({"service": {"local_socket": socket}}).to_string(),
            )
            .unwrap();
            assert_eq!(
                config_path_in(dir.path()),
                Some(dir.path().join("local-service.json"))
            );
            assert_eq!(configured_socket_in(dir.path()), Some(socket.clone()));
            fs::write(
                dir.path().join("config.json"),
                json!({"service": {"local_socket": socket}}).to_string(),
            )
            .unwrap();
            assert_eq!(
                config_path_in(dir.path()),
                Some(dir.path().join("config.json"))
            );
            fs::write(
                dir.path().join("config.json"),
                json!({"service": {"local_socket": "relative.sock"}}).to_string(),
            )
            .unwrap();
            assert_eq!(
                config_path_in(dir.path()),
                Some(dir.path().join("config.json"))
            );
            assert_eq!(configured_socket_in(dir.path()), None);
        }

        #[test]
        fn spawn_command_puts_global_flags_before_serve() {
            let home = Path::new("/home/me");
            let bin = Path::new("/opt/derby/derbyd");
            let socket = Path::new("/run/derby/derbyd.sock");
            let config = Path::new("/home/me/.config/derby/config.json");
            let args = |command: Command| {
                command
                    .get_args()
                    .map(|arg| arg.to_str().unwrap().to_owned())
                    .collect::<Vec<_>>()
            };
            assert_eq!(
                args(spawn_command(bin, home, socket, None)),
                [
                    "--home",
                    "/home/me",
                    "serve",
                    "--local-socket",
                    "/run/derby/derbyd.sock"
                ]
            );
            assert_eq!(
                args(spawn_command(bin, home, socket, Some(config))),
                [
                    "--home",
                    "/home/me",
                    "--config",
                    "/home/me/.config/derby/config.json",
                    "serve",
                    "--local-socket",
                    "/run/derby/derbyd.sock"
                ]
            );
        }

        #[test]
        fn version_guard_requires_peer_api_server_to_be_off() {
            assert!(check_version_guard(br#"{"has_peer_api_server":false}"#).is_ok());
            for version in [
                r#"{"has_peer_api_server":true}"#,
                "{}",
                "[false]",
                "not JSON",
            ] {
                assert!(
                    check_version_guard(version.as_bytes())
                        .unwrap_err()
                        .contains("PeerAPI")
                );
            }
        }

        #[test]
        fn update_available_compares_the_running_binary_sha256() {
            let dir = tempfile::tempdir().unwrap();
            let first = dir.path().join("first");
            let second = dir.path().join("second");
            fs::write(&first, "first").unwrap();
            fs::write(&second, "second").unwrap();
            let digest = file_digest(&first).unwrap();
            let mut probe = LocalProbe {
                running: true,
                binary_sha256: Some(hex(&digest)),
                ..Default::default()
            };
            assert!(!local_update_available(&probe, Some(&first)));
            assert!(local_update_available(&probe, Some(&second)));
            probe.running = false;
            assert!(!local_update_available(&probe, Some(&second)));
            probe.running = true;
            probe.binary_sha256 = None;
            probe.binary_path = None;
            assert!(local_update_available(&probe, Some(&second)));
            probe.binary_path = Some(second.clone());
            assert!(!local_update_available(&probe, Some(&second)));
            probe.binary_path = Some(first.clone());
            assert!(local_update_available(&probe, Some(&second)));
            probe.binary_path = None;
            assert!(!local_update_available(&probe, None));
            assert!(!local_update_available(&probe, Some(dir.path())));
        }

        #[cfg(unix)]
        #[test]
        fn private_dir_enforces_owner_only_directory_and_rejects_symlinks() {
            use std::os::unix::fs::{PermissionsExt, symlink};
            let dir = tempfile::tempdir().unwrap();
            let path = dir.path().join("a/b");
            private_dir(&path).unwrap();
            assert_eq!(
                fs::symlink_metadata(&path).unwrap().permissions().mode() & 0o777,
                0o700
            );
            let link = dir.path().join("link");
            symlink(&path, &link).unwrap();
            assert!(private_dir(&link).is_err());
        }
    }
}
