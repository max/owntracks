#!/usr/bin/env python3
"""Compare the stock clients' JSON contract; inputs must be disposable servers."""

import json
import os
import sys
from datetime import datetime, timedelta, timezone
from urllib.error import HTTPError
from urllib.request import Request, urlopen

old, new = sys.argv[1:]
auth = os.environ["BENCH_AUTHORIZATION"]
now = datetime.now(timezone.utc).replace(microsecond=0)
start = now - timedelta(minutes=10)


def call(base, path, data=None, headers=None):
    request = Request(
        base + path, data, headers={"Authorization": auth, **(headers or {})}
    )
    try:
        with urlopen(request, timeout=5) as response:
            return response.status, json.load(response)
    except HTTPError as exc:
        with exc:
            return exc.code, exc.read().decode()


def compare(path, data=None, headers=None):
    a, b = (call(base, path, data, headers) for base in (old, new))
    assert a == b, (path, a, b)
    return a


for device in ("contract", "contract2"):
    last_path = f"/api/0/last?user=bench&device={device}&fields=tst,lat"
    for offset, lat, becomes_latest in (
        (2, 37.3349, True),
        (1, 37.31, False),
        (2, 37.32, False),
        (3, 37.33, True),
    ):
        tst = int(start.timestamp()) + offset
        body = json.dumps(
            {
                "_type": "location",
                "tst": tst,
                "lat": lat,
                "lon": -122.009,
                "tid": "CT",
                "acc": 5,
            }
        ).encode()
        assert compare(
            "/pub",
            body,
            {
                "Content-Type": "application/json",
                "X-Limit-U": "bench",
                "X-Limit-D": device,
            },
        ) == (200, [])
        if becomes_latest:
            expected = {"tst": tst, "lat": lat}
        assert compare(last_path) == (200, [expected])
assert compare("/pub?u=bench&d=contract", b"") == (200, [])
q = "user=bench&device=contract"
status, last = compare("/api/0/last?" + q)
assert status == 200 and len(last) == 1 and last[0]["tst"] == int(start.timestamp()) + 3
compare("/api/0/last?" + q + "&fields=tst,tid,topic")
compare("/api/0/last?device=contract")
compare("/api/0/list?user=missing")
compare("/api/0/list?user=bench&device=contract")
compare("/api/0/list?user=bench&device=missing")
assert compare("/api/0/list") == (200, {"results": ["bench"]})
for path in (
    "/api/0/locations",
    "/api/0/locations?" + q + "&from=1234",
    "/api/0/locations?" + q + "&format=nope",
):
    assert compare(path)[0] >= 400
path = "/api/0/locations?" + q
assert compare(path)[1]["count"] == 4
assert compare(path + "&limit=2&fields=tst")[1]["data"] == [
    {"tst": int(start.timestamp()) + i} for i in (3, 2)
]
bound = start + timedelta(seconds=2)
assert compare(path + "&from=" + bound.strftime("%Y-%m-%dT%H:%M:%SZ"))[1]["count"] == 1
assert call(new, "/api/0/last", headers={"Authorization": ""})[0] == 401
assert call(new, "/pub?u=other", b"{}")[0] == 403
assert call(new, "/pub?d=contract2", body, {"Content-Type": "application/json"}) == (
    200,
    [],
)
assert call(new, "/api/0/locations?user=bench&device=contract2")[1]["count"] == 4
other = {
    "Authorization": os.environ["OTHER_AUTHORIZATION"],
    "Content-Type": "application/json",
}
body = json.dumps(
    {
        "_type": "location",
        "tst": int(start.timestamp()),
        "lat": 1,
        "lon": 2,
        "tag": "nul\u0000ok",
    }
).encode()
assert call(new, "/pub?d=contract", body, other) == (200, [])
assert call(new, "/api/0/list", headers=other)[1] == {"results": ["other"]}
assert call(new, "/api/0/last?user=bench", headers=other)[1] == []
assert call(new, path, headers=other)[1]["data"] == []
assert (
    "results"
    not in call(new, "/api/0/list?user=bench&device=contract", headers=other)[1]
)
assert call(new, "/api/0/last", headers=other)[1][0]["tag"] == "nul\u0000ok"
assert (
    call(new, "/api/0/locations?user=other&device=contract", headers=other)[1]["count"]
    == 1
)
assert call(new, "/api/0/last?user=other")[1] == []
assert call(new, "/pub?u=bench&d=contract", body, other)[0] == 403
print(
    "Recorder contract passed, including same-name devices, owner isolation, dedup and escaped NUL."
)
