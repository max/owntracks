#!/usr/bin/env python3
"""Replay a private OwnTracks store/rec export into a local Go Recorder."""

import argparse
import base64
import http.client
import json
import os
from pathlib import Path

# Keep real fixes and numeric telemetry, not Wi-Fi IDs, POIs, or region names.
FIELDS = {"lat", "lon", "tst", "acc", "alt", "batt", "bs", "cog", "vac", "vel"}


def load(store):
    files = sorted((store / "rec").glob("*/*/*.rec"))
    if not files:
        raise ValueError("no rec/<user>/<device>/*.rec files under the store directory")
    devices = {}
    reports = []
    skipped = 0
    for file in files:
        device = devices.setdefault(file.parent, f"fly-fixture-{len(devices) + 1}")
        with file.open(encoding="utf-8") as source:
            for line_no, line in enumerate(source, 1):
                try:
                    _, start, tail = line.partition("{")
                    report = json.loads(start + tail)
                    if not isinstance(report, dict) or not isinstance(
                        report.get("_type"), str
                    ):
                        raise ValueError
                    if report["_type"] != "location":
                        skipped += 1
                        continue
                    if not all(
                        type(report.get(k)) in (int, float)
                        and -bound <= report[k] <= bound
                        for k, bound in (("lat", 90), ("lon", 180))
                    ):
                        raise ValueError
                    if (
                        type(report.get("tst")) is not int
                        or not 0 < report["tst"] <= 253402300799
                    ):
                        raise ValueError
                    body = {
                        k: v
                        for k, v in report.items()
                        if k in FIELDS and type(v) in (int, float)
                    }
                    body.update(
                        _type="location", tid=device.rsplit("-", 1)[1][-2:].zfill(2)
                    )
                    reports.append((device, json.dumps(body, allow_nan=False)))
                except (ValueError, OverflowError):
                    month = file.relative_to(store).parts[-1]
                    raise ValueError(
                        f"invalid record in {device}/{month}, line {line_no}"
                    ) from None
    print(
        f"{len(files)} files, {len(devices)} devices, {len(reports)} locations, {skipped} non-location records skipped"
    )
    return reports


def replay(reports, port, user, password):
    auth = base64.b64encode(f"{user}:{password}".encode()).decode()
    headers = {"Authorization": f"Basic {auth}", "Content-Type": "application/json"}
    # No redirects or proxy configuration: the only destination is IPv4 loopback.
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    accepted = 0
    try:
        conn.request("GET", "/api/0/version", headers=headers)
        response = conn.getresponse()
        if (
            response.status != 200
            or json.loads(response.read()).get("git") != "owntracks-go"
        ):
            raise ValueError("target is not the authenticated Go Recorder")
        for device, body in reports:
            conn.request("POST", "/pub", body, {**headers, "X-Limit-D": device})
            response = conn.getresponse()
            if response.status != 200 or response.read().strip() != b"[]":
                raise ValueError(f"publish failed (HTTP {response.status})")
            accepted += 1
    except (ValueError, OSError, http.client.HTTPException) as exc:
        raise ValueError(
            f"stopped after {accepted} accepted reports; safe to retry: {exc}"
        ) from None
    finally:
        conn.close()
    print(f"Accepted {accepted} reports (including any duplicates ignored by Recorder)")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "store", type=Path, help="export's store directory, containing rec/"
    )
    parser.add_argument(
        "--port", type=int, default=18083, help="Go Recorder port on 127.0.0.1"
    )
    parser.add_argument(
        "--apply",
        action="store_true",
        help="write real locations; default only validates",
    )
    args = parser.parse_args()
    try:
        reports = load(args.store)
        if args.apply:
            replay(
                reports,
                args.port,
                os.getenv("RECORDER_USER", "owntracks"),
                os.getenv("RECORDER_PASSWORD", "owntracks"),
            )
        else:
            print(
                "Dry run; nothing written. Use --apply only with a private local test database."
            )
    except (ValueError, OSError) as exc:
        parser.exit(1, f"Import failed: {exc}\n")


if __name__ == "__main__":
    main()
