use crate::{HostError, local_endpoint};
use std::path::PathBuf;

#[cfg(unix)]
mod unix;
#[cfg(unix)]
pub use unix::{
    default_local_socket, local_host_name, local_installed, probe_local, terminate_process,
};

#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub struct LocalProbe {
    pub installed: bool,
    pub running: bool,
    pub version: Option<String>,
    pub state_root: Option<PathBuf>,
    pub endpoint: Option<String>,
    pub pid: Option<u32>,
    pub binary_path: Option<PathBuf>,
    pub binary_sha256: Option<String>,
    pub reason: Option<LocalProbeReason>,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, thiserror::Error)]
pub enum LocalProbeReason {
    #[error("local discovery not found")]
    DiscoveryMissing,
    #[error("invalid local discovery")]
    DiscoveryInvalid,
    #[error("unsafe local discovery")]
    DiscoveryUnsafe,
    #[error("local socket not found")]
    SocketMissing,
    #[error("unsafe local socket")]
    SocketUnsafe,
    #[error("local service unreachable")]
    Unreachable,
    #[error("local health check returned HTTP {0}")]
    Unhealthy(u16),
    #[error("invalid local health response")]
    BadResponse,
    #[error("local service unavailable on this platform")]
    Unsupported,
}

pub fn default_local_endpoint() -> Result<String, HostError> {
    local_endpoint(&default_local_socket()?)
}

pub fn probe_default_local() -> LocalProbe {
    match default_local_socket() {
        Ok(socket) => probe_local(&socket),
        Err(_) => LocalProbe {
            installed: local_installed(),
            reason: Some(if cfg!(unix) {
                LocalProbeReason::DiscoveryMissing
            } else {
                LocalProbeReason::Unsupported
            }),
            ..LocalProbe::default()
        },
    }
}

#[cfg(not(unix))]
pub fn default_local_socket() -> Result<PathBuf, HostError> {
    Err(HostError::LocalUnavailable)
}

#[cfg(not(unix))]
pub fn local_installed() -> bool {
    false
}

#[cfg(not(unix))]
pub fn local_host_name() -> Option<String> {
    None
}

#[cfg(not(unix))]
pub fn probe_local(_: &std::path::Path) -> LocalProbe {
    probe_default_local()
}

#[cfg(not(unix))]
pub fn terminate_process(_: u32) -> Result<(), String> {
    Err("local daemon control unavailable on this platform".into())
}
