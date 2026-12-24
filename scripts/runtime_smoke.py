#!/usr/bin/env python3
"""Runtime smoke test of the built binaries.

Seeds data through the public API and verifies it again after a restart and,
when asked, after an upgrade, a pg_dump/pg_restore round trip or a
ruxbase-import run. Use disposable databases only.

    runtime_smoke.py --server ./ruxbase --dev
    runtime_smoke.py --server ./ruxbase --database-url URL
        [--upgrade-from ./old-ruxbase] [--restore-database-url URL]
        [--importer ./ruxbase-import --import-database-url URL
         (--pocketbase ./pocketbase | --pb-data DIR)]
"""

from __future__ import annotations

import argparse
import json
import os
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

EMAIL = "smoke@example.invalid"
FILE_BYTES = b"ruxbase runtime smoke file\n" * 64
START_SECONDS = 300  # the first embedded PostgreSQL start downloads it
IS_WINDOWS = os.name == "nt"


class SmokeError(Exception):
    pass


def require(condition: object, message: str) -> None:
    if not condition:
        raise SmokeError(message)


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Server:
    """One running server binary (Ruxbase or PocketBase)."""

    def __init__(self, binary: str, data_dir: Path, database_url: str | None, dev: bool, log: Path):
        self.binary = str(Path(binary).resolve())
        self.flags = ["--dir", str(data_dir)] + (["--dev"] if dev else [])
        self.env = {key: value for key, value in os.environ.items() if key != "DATABASE_URL"}
        if database_url:
            self.env["DATABASE_URL"] = database_url
        self.log = log
        self.process: subprocess.Popen | None = None
        self.base = ""
        self.token = ""

    def superuser(self, password: str) -> None:
        result = subprocess.run(
            [self.binary, "superuser", "upsert", EMAIL, password, *self.flags],
            env=self.env, capture_output=True, timeout=START_SECONDS,
        )
        require(result.returncode == 0, f"superuser upsert failed: {result.stderr.decode(errors='replace')[-2000:]}")

    def __enter__(self) -> "Server":
        port = free_port()
        self.base = f"http://127.0.0.1:{port}"
        with self.log.open("ab") as output:
            self.process = subprocess.Popen(
                [self.binary, "serve", f"--http=127.0.0.1:{port}", *self.flags],
                env=self.env, stdout=output, stderr=subprocess.STDOUT,
                creationflags=subprocess.CREATE_NEW_PROCESS_GROUP if IS_WINDOWS else 0,
            )
        deadline = time.monotonic() + START_SECONDS
        while time.monotonic() < deadline:
            require(self.process.poll() is None, "the server exited during startup")
            try:
                self.request("GET", "/api/health")
                return self
            except (OSError, SmokeError):
                time.sleep(0.5)
        self.__exit__()
        raise SmokeError("the server did not become healthy")

    def __exit__(self, *_: object) -> None:
        process, self.process = self.process, None
        if process is None or process.poll() is not None:
            return
        process.send_signal(signal.CTRL_BREAK_EVENT if IS_WINDOWS else signal.SIGINT)
        try:
            process.wait(timeout=60)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
            raise SmokeError("the server did not stop on interrupt")

    def open(self, method: str, path: str, body: bytes | None = None, content_type: str | None = None):
        request = urllib.request.Request(self.base + path, data=body, method=method)
        if content_type:
            request.add_header("Content-Type", content_type)
        if self.token:
            request.add_header("Authorization", self.token)
        try:
            return urllib.request.urlopen(request, timeout=30)
        except urllib.error.HTTPError as error:
            raise SmokeError(f"{method} {path}: {error.code} {error.read()[:500]!r}") from None

    def request(self, method: str, path: str, payload: object = None) -> object:
        body = None if payload is None else json.dumps(payload).encode()
        with self.open(method, path, body, "application/json" if body else None) as response:
            raw = response.read()
        return json.loads(raw) if raw else None

    def upload(self, path: str, fields: dict[str, str], name: str) -> dict:
        boundary = secrets.token_hex(16)
        parts = [
            f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode()
            for key, value in fields.items()
        ]
        parts.append(
            f'--{boundary}\r\nContent-Disposition: form-data; name="attachment"; filename="{name}"\r\n'
            "Content-Type: text/plain\r\n\r\n".encode() + FILE_BYTES + b"\r\n"
        )
        parts.append(f"--{boundary}--\r\n".encode())
        with self.open("POST", path, b"".join(parts), f"multipart/form-data; boundary={boundary}") as response:
            return json.loads(response.read())

    def sign_in(self, password: str) -> None:
        self.token = ""
        auth = self.request("POST", "/api/collections/_superusers/auth-with-password",
                            {"identity": EMAIL, "password": password})
        self.token = auth["token"]


def next_event(stream) -> tuple[str, dict]:
    name = ""
    while True:
        line = stream.readline().decode()
        require(line, "the realtime stream closed")
        if line.startswith("event:"):
            name = line[6:].strip()
        elif line.startswith("data:"):
            return name, json.loads(line[5:])


def seed(server: Server, password: str) -> dict:
    """Create a collection, an auth record and a record with a file, and check realtime."""
    server.sign_in(password)
    server.request("POST", "/api/collections", {
        "name": "smoke", "type": "base", "listRule": "", "viewRule": "",
        "fields": [
            {"name": "title", "type": "text", "required": True},
            {"name": "attachment", "type": "file", "maxSelect": 1, "maxSize": 1 << 20},
        ],
    })
    server.request("POST", "/api/collections/users/records",
                   {"email": "member@example.invalid", "password": password, "passwordConfirm": password})
    record = server.upload("/api/collections/smoke/records", {"title": "first"}, "note.txt")

    with server.open("GET", "/api/realtime") as stream:
        name, connect = next_event(stream)
        require(name == "PB_CONNECT", f"unexpected first event {name!r}")
        server.request("POST", "/api/realtime", {"clientId": connect["clientId"], "subscriptions": ["smoke/*"]})
        second = server.request("POST", "/api/collections/smoke/records", {"title": "second"})
        _, event = next_event(stream)
        require(event["action"] == "create" and event["record"]["id"] == second["id"], f"unexpected event {event}")

    server.request("PATCH", f"/api/collections/smoke/records/{second['id']}", {"title": "updated"})
    third = server.request("POST", "/api/collections/smoke/records", {"title": "deleted"})
    server.request("DELETE", f"/api/collections/smoke/records/{third['id']}")

    return {"record": record["id"], "file": record["attachment"], "other": second["id"]}


def verify(server: Server, password: str, data: dict) -> None:
    server.sign_in(password)
    items = server.request("GET", "/api/collections/smoke/records?perPage=50")["items"]
    titles = {item["id"]: item["title"] for item in items}
    require(titles == {data["record"]: "first", data["other"]: "updated"}, f"unexpected records {titles}")
    with server.open("GET", f"/api/files/smoke/{data['record']}/{data['file']}") as response:
        require(response.read() == FILE_BYTES, "the downloaded file differs")
    server.token = ""
    auth = server.request("POST", "/api/collections/users/auth-with-password",
                          {"identity": "member@example.invalid", "password": password})
    require(auth["record"]["email"] == "member@example.invalid", "the member could not sign in")


def dump_and_restore(source_url: str, target_url: str, work: Path) -> None:
    dump = str(work / "smoke.dump")
    subprocess.run([os.environ.get("RUXBASE_PG_DUMP", "pg_dump"), "-Fc", "-f", dump, source_url],
                   check=True, timeout=600)
    subprocess.run([os.environ.get("RUXBASE_PG_RESTORE", "pg_restore"), "--exit-on-error",
                    "--no-owner", "--no-comments", "-d", target_url, dump], check=True, timeout=600)


def import_check(args: argparse.Namespace, password: str, work: Path, log: Path) -> None:
    """Import PocketBase data with ruxbase-import and verify it through Ruxbase."""
    data = None
    if args.pocketbase:
        source_dir = work / "source" / "pb_data"
        source = Server(args.pocketbase, source_dir, None, False, log)
        source.superuser(password)
        with source:
            data = seed(source, password)
            verify(source, password, data)
    else:
        source_dir = work / "source" / "pb_data"
        shutil.copytree(args.pb_data, source_dir)

    target_dir = work / "target" / "data"
    result = subprocess.run(
        [str(Path(args.importer).resolve()), "-db", args.import_database_url, "-dir", str(target_dir), str(source_dir)],
        capture_output=True, timeout=600,
    )
    require(result.returncode == 0, f"ruxbase-import failed: {result.stderr.decode(errors='replace')[-2000:]}")

    target = Server(args.server, target_dir, args.import_database_url, False, log)
    if data is None:
        target.superuser(password)
    with target:
        if data is not None:
            verify(target, password, data)
            return
        target.sign_in(password)
        collections = target.request("GET", "/api/collections?perPage=200")["items"]
        require({"demo1", "users"} <= {item["name"] for item in collections}, "collections are missing")
        stored = sorted(path for path in (source_dir / "storage" / "_pb_users_auth_").rglob("*")
                        if path.is_file() and path.parent.parent.name == "_pb_users_auth_" and path.suffix != ".attrs")
        require(stored, "the source data has no user files")
        with target.open("GET", f"/api/files/users/{stored[0].parent.name}/{stored[0].name}") as response:
            require(response.read() == stored[0].read_bytes(), "an imported file differs")


def run(args: argparse.Namespace, work: Path) -> None:
    password = secrets.token_hex(16)
    log = work / "server.log"
    # each data directory has its own parent: the servers keep their
    # automatic migrations next to it
    data_dir = work / "server" / "data"
    first = Server(args.upgrade_from or args.server, data_dir, args.database_url, args.dev, log)
    current = Server(args.server, data_dir, args.database_url, args.dev, log)

    first.superuser(password)
    with first:
        data = seed(first, password)
        verify(first, password, data)
    print("PASS seed", flush=True)

    with current:
        verify(current, password, data)
    print("PASS upgrade" if args.upgrade_from else "PASS restart", flush=True)

    if args.restore_database_url:
        dump_and_restore(args.database_url, args.restore_database_url, work)
        with Server(args.server, data_dir, args.restore_database_url, False, log) as restored:
            verify(restored, password, data)
        print("PASS restore", flush=True)

    if args.importer:
        import_check(args, password, work, log)
        print("PASS import", flush=True)


def parse(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--server", required=True)
    parser.add_argument("--dev", action="store_true", help="use the embedded PostgreSQL")
    parser.add_argument("--database-url")
    parser.add_argument("--upgrade-from", help="an older server binary that creates the data")
    parser.add_argument("--restore-database-url", help="an empty database for the restored dump")
    parser.add_argument("--importer")
    parser.add_argument("--import-database-url", help="an empty database for the import")
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--pocketbase", help="a PocketBase binary that creates the source data")
    source.add_argument("--pb-data", help="an existing pb_data directory (the repository test data)")
    args = parser.parse_args(argv)
    if args.dev == bool(args.database_url):
        parser.error("use either --dev or --database-url")
    if args.restore_database_url and not args.database_url:
        parser.error("--restore-database-url needs --database-url")
    if args.importer and not (args.import_database_url and (args.pocketbase or args.pb_data)):
        parser.error("--importer needs --import-database-url and --pocketbase or --pb-data")
    return args


def main(argv: list[str]) -> int:
    args = parse(argv)
    # the embedded PostgreSQL can keep files locked for a moment on Windows
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as directory:
        work = Path(directory)
        try:
            run(args, work)
        except (SmokeError, OSError, subprocess.SubprocessError, KeyError, ValueError) as error:
            print(f"FAIL: {error}", file=sys.stderr)
            log = work / "server.log"
            if log.exists():
                print(log.read_bytes()[-4000:].decode(errors="replace"), file=sys.stderr)
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
