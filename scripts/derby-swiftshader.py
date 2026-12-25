#!/usr/bin/env python3
"""Install just the headless test renderer, or check its pin without networking."""
import argparse
import hashlib
import os
from pathlib import Path
import subprocess
from urllib.request import Request, urlopen
import zlib

VERSION = "138.0.7204.168"
URL = f"https://storage.googleapis.com/chrome-for-testing-public/{VERSION}/linux64/chrome-headless-shell-linux64.zip"


def shared_cache_dir() -> Path:
    override = os.environ.get("DERBY_SHARED_CACHE_DIR")
    if override:
        return Path(override)
    repo_root = Path(__file__).resolve().parents[1]
    try:
        common = subprocess.check_output(
            ["git", "-C", str(repo_root), "rev-parse", "--git-common-dir"],
            text=True,
            stderr=subprocess.DEVNULL,
        ).strip()
        common_path = Path(common)
        if not common_path.is_absolute():
            common_path = (repo_root / common_path).resolve()
        else:
            common_path = common_path.resolve()
        if common_path.name == ".git":
            return common_path.parent / ".cache"
    except (OSError, subprocess.SubprocessError):
        pass
    return repo_root / ".cache"


CACHE = shared_cache_dir() / "swiftshader"
# ZIP deflate payload offsets, compressed sizes and SHA-256 of the extracted files.
# Fetch ranges only: neither download nor install the browser executable.
FILES = {
    "LICENSE.headless_shell": (373, 301199, "673d4ad1cdace3316def76eb540087198036cce4fc3a5c3a859cb616c7041088"),
    "libvk_swiftshader.so": (100531409, 1901112, "e3fc41d49e90c6cfe0560af475ad9fc455dfe03669575eecc7a8776f0f244785"),
    "libvulkan.so.1": (102432623, 220911, "533e59c6a9de7b71a9f2f367c697612b6dcfa45d3808e89b7161cc4a7756b06b"),
    "vk_swiftshader_icd.json": (118016760, 89, "c9eef28b6b984fec220ef0abfecc40b502d46946706e47bfe97707027cb818bd"),
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    for name, (start, size, digest) in FILES.items():
        path = CACHE / name
        if path.exists() and hashlib.sha256(path.read_bytes()).hexdigest() == digest:
            continue
        if args.check:
            raise SystemExit(f"Missing or mismatched SwiftShader {VERSION} file: {path}")
        request = Request(URL, headers={"Range": f"bytes={start}-{start + size - 1}"})
        with urlopen(request, timeout=60) as response:
            if response.status != 206:
                raise SystemExit("Chrome for Testing download did not honor range request")
            data = zlib.decompress(response.read(size), -15)
        if hashlib.sha256(data).hexdigest() != digest:
            raise SystemExit(f"SHA-256 mismatch: {name}")
        CACHE.mkdir(exist_ok=True, parents=True)
        path.write_bytes(data)
    print(f"Verified SwiftShader {VERSION} in {CACHE}")


if __name__ == "__main__":
    main()
