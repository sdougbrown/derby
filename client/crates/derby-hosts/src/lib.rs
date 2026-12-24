//! Saved Derby hosts and read-only local service discovery.
#![forbid(unsafe_code)]

mod host;
mod local;
mod places;

pub use host::{HostDescriptor, HostId, HostKind, local_endpoint, parse_local_endpoint};
pub use local::{
    LocalProbe, LocalProbeReason, default_local_endpoint, default_local_socket, local_host_name,
    local_installed, probe_default_local, probe_local, terminate_process,
};
pub use places::{Places, PlacesStore};

/// Derby's per-user configuration directory, shared by every platform.
pub fn user_config_dir() -> Option<std::path::PathBuf> {
    places::app_config()
}

/// Move legacy macOS Application Support files to the XDG locations.
pub fn migrate_legacy_macos_layout() {
    places::migrate_legacy_macos_layout()
}

// Derived struct deserializers also accept positional arrays; neither on-disk
// format supports positional fields. Keep duplicate-field checks in serde.
struct Object<T>(T);

impl<'de, T: serde::Deserialize<'de>> serde::Deserialize<'de> for Object<T> {
    fn deserialize<D: serde::Deserializer<'de>>(de: D) -> Result<Self, D::Error> {
        struct Visitor<T>(std::marker::PhantomData<T>);
        impl<'de, T: serde::Deserialize<'de>> serde::de::Visitor<'de> for Visitor<T> {
            type Value = Object<T>;
            fn expecting(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                f.write_str("an object")
            }
            fn visit_map<M: serde::de::MapAccess<'de>>(
                self,
                map: M,
            ) -> Result<Self::Value, M::Error> {
                T::deserialize(serde::de::value::MapAccessDeserializer::new(map)).map(Object)
            }
        }
        de.deserialize_map(Visitor(std::marker::PhantomData))
    }
}

#[derive(Debug, thiserror::Error)]
pub enum HostError {
    #[error("invalid host id")]
    InvalidId,
    #[error("invalid host name")]
    InvalidName,
    #[error("invalid host identity")]
    InvalidIdentity,
    #[error("expected unix:/absolute/path")]
    InvalidLocalEndpoint,
    #[error("expected a wss:// URL without credentials or fragment")]
    InvalidRemoteEndpoint,
    #[error("no local socket path available")]
    LocalUnavailable,
    #[error("duplicate host id")]
    DuplicateId,
    #[error("unknown active host")]
    UnknownHost,
    #[error("unsupported places version: {0}")]
    PlacesVersion(u32),
    #[error("invalid places file")]
    PlacesCorrupt,
    #[error("places file: {0}")]
    PlacesIo(#[from] std::io::Error),
}
