#!/usr/bin/env python3
"""Benchmark a disposable, empty Recorder-compatible HTTP endpoint."""

import argparse
import concurrent.futures
from datetime import datetime, timezone
import json
import os
import statistics
import time
import urllib.request

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("url")
parser.add_argument("--concurrency", type=int, default=8)
parser.add_argument("--requests", type=int, default=480)
args = parser.parse_args()
base = args.url.rstrip("/")
headers = {"Content-Type": "application/json"}
if authorization := os.getenv("BENCH_AUTHORIZATION"):
    headers["Authorization"] = authorization
start = int(time.time()) - 86400


def call(path, data=None):
    req = urllib.request.Request(base + path, data, headers)
    with urllib.request.urlopen(req, timeout=10) as response:
        return response.read()


def publish(i):
    report = {
        "_type": "location",
        "tst": start + i,
        "lat": 37.3349,
        "lon": -122.009,
        "tid": "BT",
        "acc": 5,
    }
    return call(f"/pub?u=bench&d=device-{i % 24}", json.dumps(report).encode())


def measure(label, operation):
    def timed(i):
        before = time.perf_counter()
        result = operation(i)
        return (time.perf_counter() - before) * 1000, len(result)

    with concurrent.futures.ThreadPoolExecutor(args.concurrency) as pool:
        before = time.perf_counter()
        results = list(pool.map(timed, range(args.requests)))
        elapsed = time.perf_counter() - before
    latency, sizes = zip(*results)
    p95 = statistics.quantiles(latency, n=100, method="inclusive")[94]
    print(
        f"{label:8} {args.requests / elapsed:8.0f} req/s "
        f"p50 {statistics.median(latency):6.2f} ms p95 {p95:6.2f} ms "
        f"mean {statistics.mean(sizes):.0f} B"
    )


assert args.requests >= 24 and args.concurrency >= 1
last = "/api/0/last?user=bench"


def iso(timestamp):
    return datetime.fromtimestamp(timestamp, timezone.utc).strftime(
        "%Y-%m-%dT%H:%M:%SZ"
    )


history = (
    "/api/0/locations?user=bench&device=device-0"
    f"&from={iso(start - 60)}&to={iso(start + args.requests)}"
)
measure("publish", publish)
assert len(json.loads(call(last))) == 24, "expected one last point per device"
assert len(json.loads(call(history))["data"]) == len(range(0, args.requests, 24)), (
    "wrong history size"
)
measure("latest", lambda _: call(last))
measure("history", lambda _: call(history))
assert sorted(json.loads(call("/api/0/list?user=bench"))["results"]) == sorted(
    f"device-{i}" for i in range(24)
)
assert json.loads(call("/api/0/version"))["version"] == "1.0.7"
measure("list", lambda _: call("/api/0/list?user=bench"))
measure("version", lambda _: call("/api/0/version"))
