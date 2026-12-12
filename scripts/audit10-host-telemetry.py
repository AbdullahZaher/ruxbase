#!/usr/bin/env python3
"""Read-only Linux host telemetry. Diagnostic evidence, never authorization."""
import argparse
import json
import os
import pathlib
import signal
import time

CPU_FIELDS = ("user", "nice", "system", "idle", "iowait", "irq", "softirq", "steal")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def counters(path):
    result = {}
    for line in path.read_text().splitlines():
        parts = line.split()
        if len(parts) >= 2:
            result[parts[0].rstrip(":")] = int(parts[1])
    return result


def sample(proc, disk):
    cpu = (proc / "stat").read_text().splitlines()[0].split()
    require(cpu[0] == "cpu" and len(cpu) >= 9, "invalid CPU counters")
    mem = counters(proc / "meminfo")
    vm = counters(proc / "vmstat")
    fs = os.statvfs(disk)
    pressure = {}
    for name in ("cpu", "memory", "io"):
        path = proc / "pressure" / name
        if path.exists():
            pressure[name] = {line.split()[0]: int(next(
                part.split("=")[1] for part in line.split()[1:] if part.startswith("total=")))
                for line in path.read_text().splitlines()}
    devices = {}
    for line in (proc / "diskstats").read_text().splitlines():
        p = line.split()
        require(len(p) >= 14, "invalid diskstats")
        # Linux diskstats sectors are 512-byte units. Do not sum devices:
        # partitions, device-mapper and backing disks can overlap.
        devices[p[0] + ":" + p[1]] = {
            "name": p[2], "read_sectors": int(p[5]), "write_sectors": int(p[9]),
            "io_ms": int(p[12]), "weighted_io_ms": int(p[13])}
    return {
        "wall_ns": time.time_ns(), "monotonic_ns": time.monotonic_ns(),
        "cpu_ticks": dict(zip(CPU_FIELDS, map(int, cpu[1:9]))),
        "memory_total_bytes": mem["MemTotal"] * 1024,
        "memory_available_bytes": mem["MemAvailable"] * 1024,
        "swap_in_pages": vm["pswpin"], "swap_out_pages": vm["pswpout"],
        "oom_kills": vm["oom_kill"], "disk_total_bytes": fs.f_blocks * fs.f_frsize,
        "disk_available_bytes": fs.f_bavail * fs.f_frsize,
        "pressure_total_us": pressure, "disk_devices": devices,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    parser.add_argument("--disk", type=pathlib.Path, required=True)
    parser.add_argument("--duration", type=int, required=True)
    parser.add_argument("--interval", type=int, default=1)
    args = parser.parse_args()
    require(1 <= args.interval <= 5 and args.interval * 2 <= args.duration <= 86400,
            "invalid sampling interval/duration")
    require(args.disk.is_dir(), "disk path must be an existing directory")
    proc = pathlib.Path("/proc")
    stopped = False
    def stop(*_):
        nonlocal stopped
        stopped = True
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    deadline = time.monotonic() + args.duration
    next_sample = time.monotonic()
    # Exclusive create prevents overwriting evidence. 0600, no symlinks.
    fd = os.open(args.output, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "w") as out:
        header = {"kind": "header", "schema": 1, "interval_s": args.interval,
                  "boot_id": (proc / "sys/kernel/random/boot_id").read_text().strip(),
                  "logical_cpus": os.cpu_count(), "page_bytes": os.sysconf("SC_PAGE_SIZE"),
                  "disk_path": str(args.disk.resolve()), "classification": "DIAGNOSTIC_ONLY"}
        out.write(json.dumps(header) + "\n")
        count = 0
        while True:
            row = sample(proc, args.disk)
            row.update(kind="sample", sequence=count)
            out.write(json.dumps(row, allow_nan=False) + "\n")
            out.flush()
            count += 1
            if stopped or time.monotonic() >= deadline:
                break
            next_sample += args.interval
            # Do not invent samples when the process is descheduled.
            delay = next_sample - time.monotonic()
            if delay <= 0:
                next_sample = time.monotonic()
            else:
                time.sleep(delay)
        out.write(json.dumps({"kind": "end", "samples": count,
                              "reason": "signal" if stopped else "duration",
                              "boot_id": (proc / "sys/kernel/random/boot_id").read_text().strip()}) + "\n")
        out.flush()
        os.fsync(out.fileno())


if __name__ == "__main__":
    main()
