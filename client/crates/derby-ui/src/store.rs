use derby_theme::Appearance;
use serde::{Deserialize, Serialize};
use std::{env, fs, io, path::PathBuf};

#[derive(Serialize, Deserialize)]
struct File {
    version: u32,
    #[serde(flatten)]
    appearance: Appearance,
}

pub struct AppearanceStore(PathBuf);

impl AppearanceStore {
    pub fn new(path: PathBuf) -> Self {
        Self(path)
    }

    pub fn user() -> Option<Self> {
        #[cfg(target_os = "macos")]
        let base = env::home_dir()?.join("Library/Application Support");
        #[cfg(not(target_os = "macos"))]
        let base = env::var_os("XDG_CONFIG_HOME")
            .map(PathBuf::from)
            .filter(|path| path.is_absolute())
            .or_else(|| env::home_dir().map(|path| path.join(".config")))?;
        Some(Self(base.join("derby/appearance.json")))
    }

    pub fn load(&self) -> Appearance {
        fs::read(&self.0)
            .ok()
            .and_then(|data| serde_json::from_slice::<File>(&data).ok())
            .filter(|file| file.version == 1)
            .map(|file| file.appearance)
            .unwrap_or_default()
    }

    pub fn save(&self, appearance: Appearance) -> io::Result<()> {
        save_json(
            &self.0,
            &File {
                version: 1,
                appearance,
            },
        )
    }
}

pub(crate) fn save_json(path: &std::path::Path, data: &impl Serialize) -> io::Result<()> {
    let dir = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    fs::create_dir_all(dir)?;
    let mut temp = tempfile::NamedTempFile::new_in(dir)?;
    serde_json::to_writer_pretty(&mut temp, data)?;
    temp.as_file().sync_all()?;
    temp.persist(path)?;
    #[cfg(unix)]
    fs::File::open(dir)?.sync_all()?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use derby_theme::{Accent, Density, FontSize, Scheme};

    #[test]
    fn missing_corrupt_unreadable_or_unsupported_use_defaults() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("appearance.json");
        let store = AppearanceStore::new(path.clone());
        assert_eq!(store.load(), Appearance::default());
        assert_eq!(
            AppearanceStore::new(dir.path().into()).load(),
            Appearance::default()
        );
        for invalid in [
            "{",
            r#"{"version":1,"scheme":"light"}"#,
            r#"{"version":2,"scheme":"light","accent":"cobalt","density":"compact","font_size":"large"}"#,
        ] {
            fs::write(&path, invalid).unwrap();
            assert_eq!(store.load(), Appearance::default());
        }
    }

    #[test]
    fn round_trip_and_ignore_unknown_fields() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("derby/appearance.json");
        let store = AppearanceStore::new(path.clone());
        let chosen = Appearance {
            scheme: Scheme::Light,
            accent: Accent::RaceGreen,
            density: Density::Compact,
            font_size: FontSize::Large,
        };
        store.save(chosen).unwrap();
        assert_eq!(store.load(), chosen);
        let mut json: serde_json::Value =
            serde_json::from_slice(&fs::read(&path).unwrap()).unwrap();
        json["extra"] = true.into();
        fs::write(&path, json.to_string()).unwrap();
        assert_eq!(store.load(), chosen);
    }
}
