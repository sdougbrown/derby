use crate::{HostDescriptor, HostError, HostId, HostKind, Object};
use serde::{Deserialize, Serialize};
use std::{
    collections::HashSet,
    env, fs, io,
    path::{Path, PathBuf},
};

#[derive(Clone, Debug, Eq, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct PlacesFile {
    version: u32,
    #[serde(skip_serializing_if = "Option::is_none")]
    active: Option<HostId>,
    #[serde(deserialize_with = "host_objects")]
    hosts: Vec<HostDescriptor>,
}

fn host_objects<'de, D: serde::Deserializer<'de>>(de: D) -> Result<Vec<HostDescriptor>, D::Error> {
    let hosts = Vec::<Object<HostDescriptor>>::deserialize(de)?;
    Ok(hosts.into_iter().map(|h| h.0).collect())
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Places(PlacesFile);

impl Default for Places {
    fn default() -> Self {
        Self::new()
    }
}

impl Places {
    pub fn new() -> Self {
        Self(PlacesFile {
            version: 1,
            active: None,
            hosts: vec![],
        })
    }

    pub fn hosts(&self) -> &[HostDescriptor] {
        &self.0.hosts
    }
    pub fn get(&self, id: &HostId) -> Option<&HostDescriptor> {
        self.hosts().iter().find(|h| &h.id == id)
    }
    pub fn active(&self) -> Option<&HostId> {
        self.0.active.as_ref()
    }
    pub fn local(&self) -> Option<&HostDescriptor> {
        self.hosts().iter().find(|h| h.kind == HostKind::Local)
    }

    pub fn upsert(&mut self, host: HostDescriptor) -> Result<(), HostError> {
        host.validate()?;
        if let Some(old) = self.0.hosts.iter_mut().find(|h| h.id == host.id) {
            *old = host;
        } else {
            self.0.hosts.push(host);
        }
        Ok(())
    }

    pub fn remove(&mut self, id: &HostId) -> bool {
        let Some(index) = self.hosts().iter().position(|h| &h.id == id) else {
            return false;
        };
        self.0.hosts.remove(index);
        if self.active() == Some(id) {
            self.0.active = None;
        }
        true
    }

    pub fn set_active(&mut self, id: Option<&HostId>) -> Result<(), HostError> {
        if id.is_some_and(|id| self.get(id).is_none()) {
            return Err(HostError::UnknownHost);
        }
        self.0.active = id.cloned();
        Ok(())
    }

    fn validate(&self) -> Result<(), HostError> {
        if self.0.version != 1 {
            return Err(HostError::PlacesVersion(self.0.version));
        }
        let mut ids = HashSet::new();
        for host in self.hosts() {
            host.validate()?;
            if !ids.insert(&host.id) {
                return Err(HostError::DuplicateId);
            }
        }
        if self.active().is_some_and(|id| !ids.contains(id)) {
            return Err(HostError::UnknownHost);
        }
        Ok(())
    }
}

pub struct PlacesStore(PathBuf);

impl PlacesStore {
    pub fn new(path: impl Into<PathBuf>) -> Self {
        Self(path.into())
    }

    pub fn user() -> Option<Self> {
        Some(Self(app_config()?.join("places.json")))
    }

    pub fn path(&self) -> &Path {
        &self.0
    }
    pub fn exists(&self) -> bool {
        self.path().exists()
    }

    pub fn load(&self) -> Result<Places, HostError> {
        let data = match fs::read(self.path()) {
            Ok(data) => data,
            Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Places::default()),
            Err(e) => return Err(e.into()),
        };
        let Object(file) = serde_json::from_slice(&data).map_err(|_| HostError::PlacesCorrupt)?;
        let places = Places(file);
        places.validate()?;
        Ok(places)
    }

    pub fn load_or_default(&self) -> Places {
        self.load().unwrap_or_default()
    }

    pub fn save(&self, places: &Places) -> Result<(), HostError> {
        places.validate()?;
        let dir = self
            .path()
            .parent()
            .ok_or_else(|| io::Error::from(io::ErrorKind::InvalidInput))?;
        let mut builder = fs::DirBuilder::new();
        #[cfg(unix)]
        {
            use std::os::unix::fs::DirBuilderExt;
            builder.mode(0o700);
        }
        builder.recursive(true).create(dir)?;
        let mut temp = tempfile::NamedTempFile::new_in(dir)?;
        serde_json::to_writer_pretty(&mut temp, &places.0).map_err(io::Error::from)?;
        temp.persist(self.path()).map_err(|e| e.error)?;
        Ok(())
    }
}

pub(crate) fn app_config() -> Option<PathBuf> {
    config_dir(
        cfg!(target_os = "macos"),
        env::home_dir(),
        env::var_os("XDG_CONFIG_HOME").map(PathBuf::from),
    )
}

fn config_dir(mac: bool, home: Option<PathBuf>, xdg: Option<PathBuf>) -> Option<PathBuf> {
    let home = home.filter(|p| p.is_absolute());
    if mac {
        return Some(home?.join("Library/Application Support/derby"));
    }
    let base = xdg
        .filter(|p| p.is_absolute())
        .or_else(|| home.map(|p| p.join(".config")))?;
    Some(base.join("derby"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn places_use_app_config_not_service_config() {
        let dir =
            |mac, xdg: &str| config_dir(mac, Some("/home/me".into()), Some(xdg.into())).unwrap();
        assert_eq!(dir(false, "/xdg"), Path::new("/xdg/derby"));
        assert_eq!(dir(false, "rel"), Path::new("/home/me/.config/derby"));
        assert_eq!(
            dir(true, "/xdg"),
            Path::new("/home/me/Library/Application Support/derby")
        );
    }
}
