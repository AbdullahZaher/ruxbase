#!/usr/bin/env python3
"""Copy the license files of every Go module linked into the release binaries."""

import os
import shutil
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PACKAGES = ("./examples/base", "./cmd/ruxbase-import")
SYSTEMS = ("linux", "darwin", "windows")
PREFIXES = ("license", "licence", "copying", "notice", "patents", "authors")


def go_modules():
    """(module path, version, directory) of every dependency of the release binaries."""
    found = set()
    template = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}"
    for system in SYSTEMS:
        output = subprocess.run(["go", "list", "-deps", "-f", template, *PACKAGES], cwd=ROOT, check=True,
                                capture_output=True, text=True, env={**os.environ, "GOOS": system, "CGO_ENABLED": "0"}).stdout
        found.update(tuple(line.split("\t")) for line in output.splitlines() if line)
    return sorted(found)


def copy_licenses(source, target):
    files = [f for f in Path(source).iterdir() if f.is_file() and f.name.lower().startswith(PREFIXES) and f.suffix != ".go"]
    if not files:
        raise SystemExit(f"no license file found in {source}")
    target.mkdir(parents=True, exist_ok=True)
    for file in files:
        destination = target / file.name
        shutil.copyfile(file, destination)
        destination.chmod(0o644)


def main():
    out = ROOT / "THIRD-PARTY-LICENSES/go"
    shutil.rmtree(out, ignore_errors=True)
    for path, version, directory in go_modules():
        copy_licenses(directory, out / f"{path}@{version}")
    goroot = subprocess.run(["go", "env", "GOROOT"], cwd=ROOT, check=True, capture_output=True, text=True).stdout.strip()
    copy_licenses(goroot, out / "std")


if __name__ == "__main__":
    main()
