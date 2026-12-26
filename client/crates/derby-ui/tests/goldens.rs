//! Exercise the debug binary exactly as a developer capturing a scene would.
#![cfg(debug_assertions)]

use serde_json::Value;
use std::{
    env, fs,
    io::Write,
    path::{Path, PathBuf},
    process::Command,
};

fn shared_cache_dir(repo_root: &Path) -> PathBuf {
    if let Ok(override_dir) = env::var("DERBY_SHARED_CACHE_DIR")
        && !override_dir.is_empty()
    {
        return PathBuf::from(override_dir);
    }
    if let Ok(output) = Command::new("git")
        .arg("-C")
        .arg(repo_root)
        .args(["rev-parse", "--git-common-dir"])
        .output()
        && output.status.success()
    {
        let raw = String::from_utf8_lossy(&output.stdout).trim().to_owned();
        if !raw.is_empty() {
            let common = Path::new(&raw);
            let resolved = if common.is_absolute() {
                common.to_path_buf()
            } else {
                repo_root.join(common)
            };
            if let Ok(canon) = fs::canonicalize(&resolved)
                && canon.file_name().and_then(|name| name.to_str()) == Some(".git")
                && let Some(parent) = canon.parent()
            {
                return parent.join(".cache");
            }
        }
    }
    repo_root.join(".cache")
}

#[test]
fn fixture_goldens() {
    let root = Path::new(env!("CARGO_MANIFEST_DIR"))
        .ancestors()
        .nth(3)
        .unwrap();
    let cache = shared_cache_dir(root);
    let renderer = cache.join("swiftshader");
    let icd = renderer.join("vk_swiftshader_icd.json");
    let bless = env::var("DERBY_BLESS").as_deref() == Ok("1");
    if !icd.is_file() {
        let message = "SKIP fixture_goldens: pinned SwiftShader Vulkan ICD missing. From repo root: python3 scripts/derby-swiftshader.py";
        assert!(
            !bless && env::var_os("GITHUB_ACTIONS").is_none(),
            "{message}"
        );
        writeln!(std::io::stderr().lock(), "{message}").unwrap();
        return;
    }
    assert!(
        Command::new("python3")
            .arg(root.join("scripts/derby-swiftshader.py"))
            .arg("--check")
            .status()
            .unwrap()
            .success()
    );
    let temp = tempfile::tempdir_in(cache).unwrap();
    let goldens = Path::new("tests/goldens");
    for &(scene, _) in derby_ui::SCENES {
        let size = match scene {
            "phone-landscape-composer" => "844x390",
            _ if scene.starts_with("phone-") => "390x844",
            _ if scene.starts_with("tablet-") => "820x1180",
            _ => "1280x800",
        };
        for theme in ["dark", "light"] {
            let name = format!("{scene}-{theme}");
            for (flag, ext) in [("--snap", "png"), ("--tree", "json")] {
                let file = format!("{name}.{ext}");
                let output = temp.path().join(&file);
                let result = Command::new(env!("CARGO_BIN_EXE_derby"))
                    .env("LD_LIBRARY_PATH", &renderer)
                    .env("VK_DRIVER_FILES", &icd)
                    .env("VK_ICD_FILENAMES", &icd)
                    .env_remove("WGPU_ADAPTER_NAME")
                    .env("WGPU_BACKEND", "vulkan")
                    .env("DERBY_HOST_NAME", "workstation")
                    .args([
                        "--scene", scene, "--theme", theme, "--at", "0", "--settle", "--size",
                        size, "--scale", "1", flag,
                    ])
                    .arg(&output)
                    .output()
                    .unwrap();
                assert!(
                    result.status.success(),
                    "{file}: {}",
                    String::from_utf8_lossy(&result.stderr)
                );
                let mut bytes = fs::read(&output).unwrap();
                if ext == "json" {
                    let mut tree: Value = serde_json::from_slice(&bytes).unwrap();
                    // Workspace feature unification can enable serde_json's preserve_order.
                    tree.sort_all_objects();
                    let accessibility = tree
                        .get("accessibility")
                        .expect("missing accessibility root");
                    assert!(accessibility["children"].is_array());
                    bytes = serde_json::to_vec_pretty(accessibility).unwrap();
                    bytes.push(b'\n');
                }
                let expected = goldens.join(&file);
                if bless && fs::read(&expected).as_deref().ok() != Some(&bytes) {
                    fs::write(&expected, &bytes).unwrap();
                }
                assert!(
                    fs::read(&expected).unwrap() == bytes,
                    "{file} differs; review before using DERBY_BLESS=1"
                );
            }
        }
    }
}
