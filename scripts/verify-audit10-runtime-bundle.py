#!/usr/bin/env python3
"""Verify a sealed capacity diagnostic bundle against an expected CI identity."""
import argparse
import hashlib
import importlib.util
import json
import os
import pathlib
import re
import stat
import sys
import tempfile

SPEC = importlib.util.spec_from_file_location("runtime", pathlib.Path(__file__).with_name("validate-audit10-runtime.py"))
runtime = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(runtime)

IMAGES = {
    "17": "sha256:89947206f52eac3a9df9b663df7e76987cbdc623be6576b3a524953d568700d7",
    "18": "sha256:ab49524d18df7200b74ac9a475e1db6297fc1eb57da4c214c63d10ecc4b754fa",
}
FILES = {
    "capacity.jsonl", "capacity-validated.json", "capacity-container-before.txt",
    "capacity-container-after.txt", "capacity-wal-before.json", "capacity-wal-after.json",
    "capacity-identity.json",
}
MANIFEST = "capacity-SHA256SUMS.txt"
require = runtime.require


def read_regular(root, name):
    # The artifact is untrusted; do not follow a final-component symlink.
    with os.fdopen(os.open(root/name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        st = os.fstat(f.fileno())
        require(stat.S_ISREG(st.st_mode) and 0 < st.st_size <= 64*1024*1024, "invalid artifact file")
        data = f.read(64*1024*1024+1)
        require(len(data) == st.st_size, "artifact changed or exceeded size limit")
    return data


def wal_sidecar(raw):
    row = runtime.load_json(raw.decode("utf-8"))
    require(set(row) == {"wal_files","wal_file_bytes","slot_count","slot_max_lsn_lag_bytes"}, "WAL sidecar schema mismatch")
    require(all(type(v) is int and 0 <= v <= 2**63-1 for v in row.values()), "invalid WAL sidecar counter")
    require(row["wal_files"] > 0 and row["wal_file_bytes"] >= row["wal_files"], "invalid WAL file inventory")
    require(row["slot_count"] > 0 or row["slot_max_lsn_lag_bytes"] == 0, "slot lag without slot")
    return row


def verify(root, head, major, run_id, attempt, profile):
    require(re.fullmatch(r"[0-9a-f]{40}", head) is not None and major in IMAGES, "invalid expected identity")
    require(re.fullmatch(r"[1-9][0-9]*", run_id) and re.fullmatch(r"[1-9][0-9]*", attempt), "invalid expected CI run")
    require(profile in ("smoke","extended"), "invalid expected profile")
    require(root.is_dir() and not root.is_symlink(), "invalid bundle directory")
    require({p.name for p in root.iterdir()} == FILES | {MANIFEST}, "bundle inventory mismatch")
    seal = read_regular(root, MANIFEST)
    listed = {}
    for line in seal.decode("ascii").splitlines():
        m = re.fullmatch(r"([0-9a-f]{64})  ([a-z0-9][a-z0-9.-]*)", line)
        require(m is not None and m[2] in FILES and m[2] not in listed, "invalid or duplicate manifest entry")
        listed[m[2]] = m[1]
    require(set(listed) == FILES, "incomplete manifest")
    # Recalculate from the same byte snapshot that is verified below.
    data = {name: read_regular(root, name) for name in FILES}
    require(sum(map(len,data.values())) <= 128*1024*1024, "bundle too large")
    for name, raw in data.items():
        require(hashlib.sha256(raw).hexdigest() == listed[name], "artifact checksum mismatch: "+name)
    identity = runtime.load_json(data["capacity-identity.json"].decode("utf-8"))
    expected = {"head":head,"postgres_major":major,"run_id":run_id,"attempt":attempt,
                "profile":profile,"classification":"DIAGNOSTIC_ONLY","image_id":IMAGES[major]}
    require(identity == expected, "bundle identity mismatch")
    before, after = data["capacity-container-before.txt"], data["capacity-container-after.txt"]
    require(before == after, "container identity changed")
    container = before.decode("ascii").strip().split()
    require(len(container)==3 and re.fullmatch(r"[a-f0-9]{64}", container[0])
            and container[1]==IMAGES[major] and re.fullmatch(r"[1-9][0-9]*", container[2]), "container identity malformed")
    wal = {when: wal_sidecar(data[f"capacity-wal-{when}.json"]) for when in ("before","after")}
    with tempfile.TemporaryDirectory() as tmp:
        raw = pathlib.Path(tmp)/"capacity.jsonl"
        raw.write_bytes(data["capacity.jsonl"])
        derived = runtime.validate(raw,profile)
    claimed = runtime.load_json(data["capacity-validated.json"].decode("utf-8"))
    # Canonical JSON equality distinguishes booleans from integer zero.
    require(json.dumps(claimed,sort_keys=True,allow_nan=False)==json.dumps(derived,sort_keys=True,allow_nan=False),
            "derived report mismatch")
    require({p.name for p in root.iterdir()} == FILES | {MANIFEST} and read_regular(root,MANIFEST)==seal,
            "bundle changed during verification")
    for name, raw in data.items():
        require(read_regular(root,name)==raw, "artifact changed during verification")
    return {"classification":"DIAGNOSTIC_ONLY","qualification_pass":False,"production_authorized":False,
            "formal_verdict":"NOT_EVALUABLE","bundle_integrity":"VERIFIED","identity":identity,
            "manifest_sha256":hashlib.sha256(seal).hexdigest(),"wal_sidecars":wal}


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("bundle",type=pathlib.Path)
    for key in ("head","major","run-id","attempt","profile"):
        p.add_argument("--"+key,required=True)
    a = p.parse_args()
    try:
        print(json.dumps(verify(a.bundle,a.head,a.major,a.run_id,a.attempt,a.profile),indent=2,allow_nan=False))
    except (ValueError,KeyError,TypeError,OSError,IndexError,OverflowError) as e:
        print(json.dumps({"qualification_pass":False,"formal_verdict":"NOT_EVALUABLE","error":str(e)}))
        return 2
    return 0


if __name__=="__main__":
    sys.exit(main())
