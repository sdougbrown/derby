#!/usr/bin/env python3
"""Probe Derby's required local-filesystem atomic replacement sequence."""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import shutil
import tempfile


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "base",
        nargs="?",
        default=".",
        help="existing directory on the filesystem to probe",
    )
    args = parser.parse_args()

    base = Path(args.base).expanduser().resolve(strict=True)
    if not base.is_dir():
        raise SystemExit(f"not a directory: {base}")

    probe = Path(tempfile.mkdtemp(prefix=".derby-durability-", dir=base))
    os.chmod(probe, 0o700)
    target = probe / "catalog.json"
    temporary = probe / ".catalog.json.tmp"
    payload = b'{"schema_version":1}\n'

    try:
        fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as stream:
            stream.write(payload)
            stream.flush()
            os.fsync(stream.fileno())

        os.replace(temporary, target)
        directory_fd = os.open(probe, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)

        if target.read_bytes() != payload:
            raise SystemExit("published bytes did not match")
        if target.stat().st_mode & 0o777 != 0o600:
            raise SystemExit("published mode was not 0600")

        print(f"PASS base={base} sequence=write,flush,file-fsync,replace,directory-fsync mode=0600")
    finally:
        shutil.rmtree(probe, ignore_errors=True)
        directory_fd = os.open(base, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)


if __name__ == "__main__":
    main()
