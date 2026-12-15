use crate::HostError;
use serde::{Deserialize, Serialize};
use std::{
    fmt,
    path::{Path, PathBuf},
    str::FromStr,
};
use url::Url;

#[derive(Clone, Debug, Eq, PartialEq, Hash, Ord, PartialOrd, Serialize, Deserialize)]
#[serde(try_from = "String")]
pub struct HostId(String);

impl HostId {
    pub fn new(id: impl Into<String>) -> Result<Self, HostError> {
        let id = id.into();
        if !(1..=64).contains(&id.len())
            || !id
                .bytes()
                .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'_' | b'-'))
        {
            return Err(HostError::InvalidId);
        }
        Ok(Self(id))
    }

    pub fn local() -> Self {
        Self("local".into())
    }

    pub fn as_str(&self) -> &str {
        &self.0
    }
}

impl fmt::Display for HostId {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

impl FromStr for HostId {
    type Err = HostError;
    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Self::new(s)
    }
}

impl TryFrom<String> for HostId {
    type Error = HostError;
    fn try_from(id: String) -> Result<Self, Self::Error> {
        Self::new(id)
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HostKind {
    Local,
    Remote,
}

#[derive(Clone, Debug, Eq, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct HostDescriptor {
    pub id: HostId,
    pub kind: HostKind,
    pub name: String,
    pub endpoint: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub identity: Option<String>,
}

impl HostDescriptor {
    pub fn local(
        id: HostId,
        name: impl Into<String>,
        socket_path: &Path,
    ) -> Result<Self, HostError> {
        let host = Self {
            id,
            kind: HostKind::Local,
            name: name.into(),
            endpoint: local_endpoint(socket_path)?,
            identity: None,
        };
        host.validate()?;
        Ok(host)
    }

    pub fn remote(
        id: HostId,
        name: impl Into<String>,
        endpoint: impl Into<String>,
        identity: Option<String>,
    ) -> Result<Self, HostError> {
        let host = Self {
            id,
            kind: HostKind::Remote,
            name: name.into(),
            endpoint: endpoint.into(),
            identity,
        };
        host.validate()?;
        Ok(host)
    }

    pub fn validate(&self) -> Result<(), HostError> {
        if !valid_label(&self.name, 80) {
            return Err(HostError::InvalidName);
        }
        if self.identity.as_ref().is_some_and(|s| !valid_label(s, 128)) {
            return Err(HostError::InvalidIdentity);
        }
        match self.kind {
            HostKind::Local => socket_path(&self.endpoint).map(|_| ()),
            HostKind::Remote => validate_remote(&self.endpoint),
        }
    }
}

pub(crate) fn valid_label(s: &str, max: usize) -> bool {
    !s.trim().is_empty() && s.chars().count() <= max && !s.contains(char::is_control)
}

fn validate_remote(endpoint: &str) -> Result<(), HostError> {
    let url = Url::parse(endpoint).map_err(|_| HostError::InvalidRemoteEndpoint)?;
    // Check the literal authority too: URL parsing repairs extra slashes and strips controls.
    let authority = endpoint
        .strip_prefix("wss://")
        .and_then(|s| s.split(['/', '?']).next())
        .unwrap_or_default();
    if authority.is_empty()
        || authority.contains('@')
        || endpoint.contains('\\')
        || endpoint.contains(|c: char| c.is_control() || c.is_whitespace())
        || url.host().is_none()
        || !url.username().is_empty()
        || url.password().is_some()
        || url.fragment().is_some()
    {
        return Err(HostError::InvalidRemoteEndpoint);
    }
    Ok(())
}

pub fn local_endpoint(socket: &Path) -> Result<String, HostError> {
    let path = socket.to_str().ok_or(HostError::InvalidLocalEndpoint)?;
    let endpoint = format!("unix:{path}");
    socket_path(&endpoint)?;
    Ok(endpoint)
}

pub fn parse_local_endpoint(endpoint: &str) -> Result<PathBuf, HostError> {
    socket_path(endpoint).map(PathBuf::from)
}

fn socket_path(endpoint: &str) -> Result<&str, HostError> {
    let path = endpoint
        .strip_prefix("unix:")
        .ok_or(HostError::InvalidLocalEndpoint)?;
    if !path.starts_with('/')
        || path[1..].split('/').any(|s| matches!(s, "" | "." | ".."))
        || path.contains(['?', '#'])
        || path.contains(char::is_control)
    {
        return Err(HostError::InvalidLocalEndpoint);
    }
    Ok(path)
}
