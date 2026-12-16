use super::*;
use derby_state::submission::{Effect, Record};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::io;
#[cfg(not(target_arch = "wasm32"))]
use std::{fs, path::Path};

#[derive(Default, Serialize, Deserialize)]
pub(super) struct Saved {
    pub selected: Option<String>,
    pub bindings: BTreeMap<String, Option<String>>,
    pub hidden: std::collections::BTreeSet<String>,
    pub drafts: BTreeMap<String, String>,
    #[serde(default)]
    pub draft_pills: BTreeMap<String, Vec<crate::draft::SavedPill>>,
    pub records: BTreeMap<String, Record>,
    #[serde(default)]
    pub new_project: Option<String>,
    #[serde(default)]
    pub new_location_chosen: bool,
}
#[derive(Serialize, Deserialize)]
struct File {
    version: u32,
    endpoint: String,
    data: Saved,
}

pub(super) struct Journal {
    #[cfg(not(target_arch = "wasm32"))]
    pub dir: PathBuf,
    #[cfg(target_arch = "wasm32")]
    pub blobs: BTreeMap<String, derby_link::UploadFile>,
    file: File,
    pub dirty: bool,
    #[cfg(not(target_arch = "wasm32"))]
    _lock: fs::File,
}

#[cfg(not(target_arch = "wasm32"))]
pub fn state_root() -> Option<PathBuf> {
    let base = std::env::var_os("XDG_STATE_HOME")
        .map(PathBuf::from)
        .filter(|p| p.is_absolute())
        .or_else(|| std::env::home_dir().map(|p| p.join(".local/state")))?;
    Some(base.join("derby/hosts"))
}

pub(super) fn key(id: &str) -> String {
    format!("{:x}", Sha256::digest(id.as_bytes()))
}
impl Journal {
    #[cfg(target_arch = "wasm32")]
    pub fn memory(endpoint: &str) -> Self {
        Self {
            blobs: BTreeMap::new(),
            file: File {
                version: 1,
                endpoint: key(endpoint),
                data: Saved::default(),
            },
            dirty: false,
        }
    }
    #[cfg(not(target_arch = "wasm32"))]
    pub fn open(root: &Path, host: &HostDescriptor, store: &mut Store) -> io::Result<Self> {
        let dir = root.join(key(host.id.as_str()));
        let mut builder = fs::DirBuilder::new();
        #[cfg(unix)]
        {
            use std::os::unix::fs::DirBuilderExt;
            builder.mode(0o700);
        }
        builder.recursive(true).create(&dir)?;
        if dir.symlink_metadata()?.is_symlink() {
            return Err(io::ErrorKind::PermissionDenied.into());
        }
        let lock = fs::File::options()
            .create(true)
            .truncate(false)
            .write(true)
            .open(dir.join("lock"))?;
        lock.try_lock().map_err(io::Error::other)?;
        let file: File = match fs::read(dir.join("state.json")) {
            Ok(bytes) => serde_json::from_slice(&bytes)?,
            Err(e) if e.kind() == io::ErrorKind::NotFound => File {
                version: 1,
                endpoint: key(&host.endpoint),
                data: Saved::default(),
            },
            Err(e) => return Err(e),
        };
        if file.version != 1 || file.endpoint != key(&host.endpoint) {
            return Err(io::ErrorKind::InvalidData.into());
        }
        store
            .restore_submissions(file.data.records.values().cloned())
            .map_err(|_| io::ErrorKind::InvalidData)?;
        Ok(Self {
            dir,
            file,
            dirty: false,
            _lock: lock,
        })
    }
    pub fn saved(&self) -> &Saved {
        &self.file.data
    }
    pub fn edit(&mut self) -> &mut Saved {
        self.dirty = true;
        &mut self.file.data
    }
    pub fn flush<L: Link>(&mut self, driver: &mut Core<L>) -> io::Result<()> {
        loop {
            let effects = driver.take_submission_effects();
            if effects.is_empty() && !self.dirty {
                return Ok(());
            }
            let mut ack = vec![];
            let mut replaced = vec![];
            for effect in effects {
                match effect {
                    Effect::PersistSubmission(r) => {
                        ack.push(r.persistence_id());
                        replaced.extend(self.edit().records.insert(r.submission_id().into(), r));
                    }
                    Effect::ForgetSubmission(id) => {
                        let Some(r) = self.edit().records.remove(&id) else {
                            continue;
                        };
                        if let Some(s) = driver.store().session(r.session_id())
                            && matches!(s.submission().status(),Some(derby_state::submission::Status::Accepted{submission_id,..}) if submission_id==id)
                        {
                            self.edit().drafts.remove(r.session_id());
                            self.edit().draft_pills.remove(r.session_id());
                        }
                        replaced.push(r);
                    }
                }
            }
            #[cfg(not(target_arch = "wasm32"))]
            crate::store::save_json(&self.dir.join("state.json"), &self.file)?;
            self.dirty = false;
            // A crash before the atomic replace must leave the old draft usable.
            for old in replaced.iter().flat_map(Record::uploads) {
                if !self
                    .saved()
                    .records
                    .values()
                    .flat_map(Record::uploads)
                    .any(|u| u.local_id == old.local_id)
                {
                    #[cfg(not(target_arch = "wasm32"))]
                    let _ = fs::remove_file(composer::blob(self, &old.local_id));
                    #[cfg(target_arch = "wasm32")]
                    self.blobs.remove(&old.local_id);
                }
            }
            for id in ack {
                driver.submission_persisted(&id)
            }
        }
    }
}
