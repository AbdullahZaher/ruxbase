#!/usr/bin/env python3
"""Copy the license files of every Go module linked into the release binaries."""

import functools
import os
import shutil
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PACKAGES = ("./examples/base", "./cmd/ruxbase-import")
# every target built by .goreleaser.yaml
TARGETS = (*(("linux", arch) for arch in ("amd64", "arm64", "arm", "s390x", "ppc64le")),
           *((system, arch) for system in ("darwin", "windows") for arch in ("amd64", "arm64")))
PREFIXES = ("license", "licence", "copying", "notice", "patents", "authors")
# notices the prefixes miss: ported code (ATTRIB) and generated data whose source license is elsewhere
EXTRA = {"github.com/dlclark/regexp2/v2": ("ATTRIB", "internal/unicodegen/UNICODE-LICENSE.txt")}


@functools.lru_cache(maxsize=None)
def linked_packages():
    """(module path, version, module directory, package directory) of every dependency package."""
    found = set()
    template = "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}\t{{.Dir}}{{end}}{{end}}"
    for system, arch in TARGETS:
        output = subprocess.run(["go", "list", "-deps", "-f", template, *PACKAGES], cwd=ROOT, check=True,
                                capture_output=True, text=True, env={**os.environ, "GOOS": system, "GOARCH": arch, "GOARM": "7", "CGO_ENABLED": "0"}).stdout
        found.update(tuple(line.split("\t")) for line in output.splitlines() if line)
    return tuple(sorted(found))


def go_modules():
    """(module path, version, directory) of every dependency of the release binaries."""
    return sorted({entry[:3] for entry in linked_packages()})


def license_files(module_dir):
    """License files of the module root and of every directory leading to a linked package."""
    root = Path(module_dir)
    directories = {root}
    for _, _, directory, package in linked_packages():
        if Path(directory) == root:
            path = Path(package)
            while path != root:
                directories.add(path)
                path = path.parent
    found = {f for d in directories for f in d.iterdir()
             if f.is_file() and f.name.lower().startswith(PREFIXES) and f.suffix != ".go"}
    found.update(root / extra for module, _, directory, _ in linked_packages()
                 if Path(directory) == root for extra in EXTRA.get(module, ()))
    return sorted(found)


def copy_licenses(files, source, target):
    if not files:
        raise SystemExit(f"no license file found in {source}")
    for file in files:
        destination = target / file.relative_to(source)
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(file, destination)
        destination.chmod(0o644)


def main():
    out = ROOT / "THIRD-PARTY-LICENSES/go"
    shutil.rmtree(out, ignore_errors=True)
    for path, version, directory in go_modules():
        copy_licenses(license_files(directory), Path(directory), out / f"{path}@{version}")
    goroot = Path(subprocess.run(["go", "env", "GOROOT"], cwd=ROOT, check=True, capture_output=True, text=True).stdout.strip())
    copy_licenses([goroot / "LICENSE", goroot / "PATENTS"], goroot, out / "std")


if __name__ == "__main__":
    main()
