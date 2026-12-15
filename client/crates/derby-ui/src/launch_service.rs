//! Local discovery and service commands. Only called by the launch worker.
use derby_hosts::{
    LocalProbe, PlacesStore, default_local_socket, local_installed, probe_default_local,
    probe_local,
};
use serde_json::{Value, json};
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
}

pub(super) const MISSING: &str = "Could not find derbyd. Set DERBY_DERYBD to its path, place derbyd beside Derby, or add it to PATH.";

pub(super) struct Local {
    pub probe: LocalProbe,
    pub error: Option<String>,
}

pub(super) fn work(task: Task, socket: Option<PathBuf>) -> Local {
    let error = if task == Task::Check {
        None
    } else {
        start(task).err()
    };
    let deadline = Instant::now() + Duration::from_secs(30);
    loop {
        let probe = socket
            .as_deref()
            .map_or_else(probe_default_local, probe_local);
        if probe.running || error.is_some() {
            return Local { probe, error };
        }
        if task == Task::Check {
            let error = (!probe.installed && binary().is_none()).then(|| MISSING.into());
            return Local { probe, error };
        }
        if Instant::now() >= deadline {
            return Local {
                probe,
                error: Some("Derby did not become ready within 30 seconds.".into()),
            };
        }
        thread::sleep(Duration::from_millis(250));
    }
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
    let bin = binary()
        .or_else(|| {
            if task != Task::Start || !local_installed() {
                return None;
            }
            let root = env::var_os("DERBY_CONFIG_ROOT")
                .map(PathBuf::from)
                .filter(|p| p.is_absolute())
                .or_else(|| {
                    if cfg!(target_os = "macos") {
                        Some(home.join("Library/Application Support/Derby/config"))
                    } else {
                        config.parent().map(Path::to_owned)
                    }
                })?;
            Some(root.join("service-v2/derbyd"))
        })
        .ok_or(MISSING)?;
    service(
        task,
        &home,
        &config,
        &default_local_socket().map_err(|e| e.to_string())?,
        &bin,
        run,
    )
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
    #[derive(serde::Deserialize)]
    struct Version {
        has_peer_api_server: bool,
    }
    let guard: Version =
        serde_json::from_slice(&version).map_err(|_| "Cannot verify the derbyd PeerAPI guard.")?;
    if guard.has_peer_api_server {
        return Err(
            "This derbyd includes the PeerAPI server. Use a build with ts_omit_peerapiserver."
                .into(),
        );
    }
    prepare(config, socket).map_err(|e| format!("{}: {e}", config.display()))?;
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
    if task == Task::Install {
        cmd.args(["install", "--binary"]).arg(bin);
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

fn prepare(path: &Path, socket: &Path) -> io::Result<()> {
    let dir = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    private_dir(dir)?;
    match fs::symlink_metadata(path) {
        Ok(meta) => {
            if !meta.is_file() {
                return Err(io::Error::other("expected a regular file"));
            }
            let existing: Value = serde_json::from_slice(&fs::read(path)?)?;
            if existing["service"]["local_socket"] != json!(socket) {
                return Err(io::Error::other(
                    "different local socket; config left unchanged",
                ));
            }
            return Ok(());
        }
        Err(e) if e.kind() == io::ErrorKind::NotFound => (),
        Err(e) => return Err(e),
    }
    let mut config: Value = serde_json::from_str(include_str!(
        "../../../../contracts/fixtures/config/valid/defaults.json"
    ))?;
    config["service"] = json!({"local_socket": socket});
    let mut temp = tempfile::NamedTempFile::new_in(dir)?;
    serde_json::to_writer_pretty(&mut temp, &config)?;
    temp.as_file().sync_all()?;
    temp.persist_noclobber(path).map_err(|e| e.error)?;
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
