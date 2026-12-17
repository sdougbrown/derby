//! Pasted local file references: an absolute path or file URI becomes one
//! pill naming the file where the session reads it, copying outside files
//! into `attachments/` with a `.gitignore`.
use std::fs::{self, OpenOptions};
use std::io::{self, Write};
use std::path::{Path, PathBuf};

const ATTACHMENTS: &str = "attachments";

/// Reads a paste as a candidate local path (quoted or not, `file://` URI
/// included). Nothing touches the filesystem here.
pub(crate) fn candidate(text: &str) -> Option<String> {
    let mut reference = text.trim();
    if reference.len() >= 2 {
        let bytes = reference.as_bytes();
        let first = bytes[0];
        if (first == b'\'' || first == b'"') && bytes[bytes.len() - 1] == first {
            reference = &reference[1..reference.len() - 1];
        }
    }
    if reference.len() >= 7 && reference[..7].eq_ignore_ascii_case("file://") {
        let rest = &reference[7..];
        let (host, path) = match rest.find('/') {
            Some(0) => ("", rest),
            Some(at) => (&rest[..at], &rest[at..]),
            None => (rest, ""),
        };
        if !host.is_empty() && !host.eq_ignore_ascii_case("localhost") {
            return None;
        }
        let path = percent_decode(path)?;
        if !Path::new(&path).is_absolute() {
            return None;
        }
        return (!path.chars().any(char::is_control)).then_some(path);
    }
    let path = Path::new(reference);
    if !path.is_absolute() || reference.chars().any(char::is_control) {
        return None;
    }
    Some(reference.to_owned())
}

fn percent_decode(text: &str) -> Option<String> {
    let bytes = text.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut at = 0;
    while at < bytes.len() {
        if bytes[at] == b'%' {
            let hi = hex(*bytes.get(at + 1)?)?;
            let lo = hex(*bytes.get(at + 2)?)?;
            out.push(hi << 4 | lo);
            at += 3;
        } else {
            out.push(bytes[at]);
            at += 1;
        }
    }
    String::from_utf8(out).ok()
}

fn hex(byte: u8) -> Option<u8> {
    match byte {
        b'0'..=b'9' => Some(byte - b'0'),
        b'a'..=b'f' => Some(byte - b'a' + 10),
        b'A'..=b'F' => Some(byte - b'A' + 10),
        _ => None,
    }
}

fn unescape(path: &str) -> String {
    let mut out = String::with_capacity(path.len());
    let mut escaped = false;
    for c in path.chars() {
        if c == '\\' && !escaped {
            escaped = true;
            continue;
        }
        escaped = false;
        out.push(c);
    }
    out
}

/// Confirms a candidate names a regular file, trying the unescaped reading
/// when the escaped one names nothing.
pub(crate) fn confirm(candidate: &str) -> Option<PathBuf> {
    let mut paths = vec![PathBuf::from(candidate)];
    if candidate.contains('\\') {
        paths.push(PathBuf::from(unescape(candidate)));
    }
    paths
        .into_iter()
        .find(|path| fs::metadata(path).is_ok_and(|meta| meta.is_file()))
}

/// Where the model reads a pasted file from: relative to the working
/// directory when already inside it, otherwise copied under `attachments/`.
pub(crate) fn land(working_dir: &Path, source: &Path) -> io::Result<String> {
    if working_dir.as_os_str().is_empty() || working_dir == Path::new("-") {
        return Err(io::Error::new(
            io::ErrorKind::NotFound,
            "the session's working directory is not known yet",
        ));
    }
    if let Ok(relative) = source.strip_prefix(working_dir)
        && !relative.as_os_str().is_empty()
    {
        return Ok(relative.to_string_lossy().replace('\\', "/"));
    }
    let dir = working_dir.join(ATTACHMENTS);
    match fs::create_dir(&dir) {
        Ok(()) => {
            fs::write(dir.join(".gitignore"), "*\n")?;
        }
        Err(error) if error.kind() == io::ErrorKind::AlreadyExists => {}
        Err(error) => return Err(error),
    }
    if !fs::symlink_metadata(&dir)?.file_type().is_dir() {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("not an attachment directory: {}", dir.display()),
        ));
    }
    let name = source
        .file_name()
        .ok_or_else(|| {
            io::Error::new(io::ErrorKind::InvalidInput, "the pasted path names no file")
        })?
        .to_string_lossy()
        .into_owned();
    let mut input = fs::File::open(source)?;
    let (mut output, landed) = unique(&dir, &name)?;
    if let Err(error) = io::copy(&mut input, &mut output).and_then(|_| output.flush()) {
        let _ = output.sync_all();
        drop(output);
        let _ = fs::remove_file(&landed);
        return Err(error);
    }
    drop(output);
    let base = landed
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .unwrap_or(name);
    Ok(format!("{ATTACHMENTS}/{base}"))
}

fn unique(dir: &Path, name: &str) -> io::Result<(fs::File, PathBuf)> {
    let path = Path::new(name);
    let stem = path
        .file_stem()
        .map(|s| s.to_string_lossy().into_owned())
        .unwrap_or_else(|| name.to_owned());
    let extension = path
        .extension()
        .map(|e| format!(".{}", e.to_string_lossy()))
        .unwrap_or_default();
    for n in 0u32.. {
        let candidate = if n == 0 {
            name.to_owned()
        } else {
            format!("{stem}-{n}{extension}")
        };
        let landed = dir.join(&candidate);
        match OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&landed)
        {
            Ok(file) => return Ok((file, landed)),
            Err(error) if error.kind() == io::ErrorKind::AlreadyExists => continue,
            Err(error) => return Err(error),
        }
    }
    unreachable!()
}

pub(crate) fn reference(path: &str) -> String {
    format!("[Pasted file: {path}]")
}

pub(crate) fn label(source: &Path) -> String {
    let name = source
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .unwrap_or_default();
    format!("[{}]", name.replace(['\r', '\n'], " "))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn candidate_reads_absolute_paths_and_file_uris_only() {
        assert_eq!(candidate("/tmp/a b\n"), Some("/tmp/a b".into()));
        assert_eq!(candidate("'/tmp/a b'\n"), Some("/tmp/a b".into()));
        assert_eq!(
            candidate("file:///tmp/a%20b.png"),
            Some("/tmp/a b.png".into())
        );
        assert_eq!(
            candidate("file://localhost/tmp/a.png"),
            Some("/tmp/a.png".into())
        );
        assert_eq!(candidate("file://elsewhere/tmp/a.png"), None);
        assert_eq!(candidate("a/b.png"), None);
        assert_eq!(candidate("/tmp/a\n/tmp/b"), None);
        assert_eq!(candidate("see /tmp/a"), None);
    }

    #[test]
    fn land_keeps_inside_files_and_copies_outside_ones() {
        let root = tempfile::tempdir().unwrap();
        let work = root.path().join("work");
        let other = root.path().join("other");
        fs::create_dir_all(work.join("docs")).unwrap();
        fs::create_dir_all(&other).unwrap();
        let inside = work.join("docs/notes.txt");
        fs::write(&inside, "notes").unwrap();
        assert_eq!(land(&work, &inside).unwrap(), "docs/notes.txt");
        assert!(!work.join(ATTACHMENTS).exists());

        let first = other.join("shot.png");
        fs::write(&first, "first").unwrap();
        assert_eq!(land(&work, &first).unwrap(), "attachments/shot.png");
        assert_eq!(
            fs::read_to_string(work.join("attachments/.gitignore")).unwrap(),
            "*\n"
        );
        let second = other.join("shot.png");
        fs::write(&second, "second").unwrap();
        assert_eq!(land(&work, &second).unwrap(), "attachments/shot-1.png");
        assert_eq!(
            fs::read(work.join("attachments/shot.png")).unwrap(),
            b"first"
        );
        assert_eq!(
            fs::read(work.join("attachments/shot-1.png")).unwrap(),
            b"second"
        );
    }

    #[test]
    fn unreadable_candidate_is_not_a_file() {
        let root = tempfile::tempdir().unwrap();
        let dir = root.path().join("folder");
        fs::create_dir(&dir).unwrap();
        assert!(confirm(dir.to_str().unwrap()).is_none());
        let gone = root.path().join("gone.png");
        assert!(confirm(gone.to_str().unwrap()).is_none());
        let spaced = root.path().join("my shot.png");
        fs::write(&spaced, "png").unwrap();
        let escaped = spaced.to_string_lossy().replace(' ', "\\ ");
        assert_eq!(confirm(&escaped), Some(spaced));
    }
}
