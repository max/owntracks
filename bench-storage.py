#!/usr/bin/env python3
"""Postgres schema ablation on disposable synthetic data. No project DB access."""

import json
import sys
import random
import re
import statistics
import subprocess as sp
import tempfile
from pathlib import Path

N = 48000
TRIALS = 3
variants = sys.argv[1:] or (
    "dual",
    "jsonb",
    "text",
    "json",
    "text_hot",
    "text_heads",
    "extras",
    "native_acc",
    "json_coords",
)


def run(*cmd, **opts):
    return sp.run(
        cmd, text=True, capture_output=True, check=True, **opts
    ).stdout.strip()


with tempfile.TemporaryDirectory() as tmp:
    db = run(
        "docker",
        "run",
        "-d",
        "--rm",
        "--network",
        "none",
        "--cpus",
        "2",
        "--memory",
        "1g",
        "-v",
        f"{tmp}:/bench:ro",
        "-e",
        "POSTGRES_HOST_AUTH_METHOD=trust",
        "postgres:18-alpine",
    )

    def execdb(*cmd, **opts):
        return run("docker", "exec", "-i", db, *cmd, **opts)

    def sql(s):
        return execdb(
            "psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", input=s
        )

    try:
        execdb("sh", "-c", "until pg_isready -h 127.0.0.1; do sleep 1; done")
        # Precompute inputs so all schemas receive the same enriched report text.
        sql(f"""CREATE TABLE fixture AS SELECT i,'bench'::text u, 'd'||(i%24) d, 1700000000+i t,
          37.0+(i%1000)*0.00001::float8 lat,-122.0-(i%997)*0.00001::float8 lon, (i%10)+1 acc
          FROM generate_series(1,{N + 4800}) i;
          ALTER TABLE fixture ADD PRIMARY KEY (i);
          ALTER TABLE fixture ADD extras jsonb, ADD wire text;
          UPDATE fixture SET extras=jsonb_build_object('_type','location','_http',true,'m',2,'tid','IS','vel',2,
           'alt',23,'acc',acc,'ghash','9q9hrse','inregions','[]'::jsonb,'inrids','[]'::jsonb,
           'isotst',to_char(to_timestamp(t),'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
           'isorcv',to_char(to_timestamp(t),'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
           'disptst',to_char(to_timestamp(t),'YYYY-MM-DD HH24:MI:SS'));
          UPDATE fixture SET wire=(extras||jsonb_build_object('tst',t,'lat',lat,'lon',lon))::text;
          VACUUM ANALYZE fixture;""")
        print(sql("SELECT version(); SHOW synchronous_commit; SHOW fsync;"), flush=True)
        results = {v: [] for v in variants}
        for trial in range(TRIALS):
            order = list(variants)
            random.Random(51 + trial).shuffle(order)
            for v in order:
                coords = v != "json_coords"
                norm = v in ("extras", "native_acc")
                acc = v == "native_acc"
                extra_col = (
                    ", lat float8 NOT NULL, lon float8 NOT NULL" if coords else ""
                )
                cols = (
                    "u,d,t"
                    + (",lat,lon" if coords else "")
                    + (",acc" if acc else "")
                    + ",payload"
                )
                vals = cols.removesuffix("payload") + (
                    {
                        "extras": "extras",
                        "native_acc": "(extras-'acc')",
                        "text": "wire",
                        "text_hot": "wire",
                        "json": "wire::json",
                    }.get(v, "wire::jsonb")
                )
                hot = v in ("text_hot", "text_heads")
                if v == "text_heads":
                    vals = cols.removesuffix("payload") + "wire"
                hot_value = (
                    "(f.extras - 'isorcv' || jsonb_build_object('tst',f.t,'lat',f.lat,'lon',f.lon,'username',f.u,'device',f.d,'topic','owntracks/'||f.u||'/'||f.d))::text"
                    if v == "text_heads"
                    else "payload::jsonb"
                )
                payload_type = (
                    "text"
                    if v in ("text", "text_hot", "text_heads")
                    else "json"
                    if v == "json"
                    else "jsonb"
                )
                wire = {
                    "dual": "wire_payload",
                    "text": "payload",
                    "text_hot": "payload",
                    "text_heads": "payload",
                    "json": "payload::text",
                    "extras": "(payload||jsonb_build_object('tst',t,'lat',lat,'lon',lon))::text",
                    "native_acc": "(payload||jsonb_build_object('tst',t,'lat',lat,'lon',lon,'acc',acc))::text",
                }.get(v, "payload::text")
                lat, lon = (
                    ("lat", "lon")
                    if coords
                    else ("((payload->>'lat')::float8)", "((payload->>'lon')::float8)")
                )
                sql(f"""DROP TABLE IF EXISTS heads, points; DROP SEQUENCE IF EXISTS feed; CREATE SEQUENCE feed START {N + 1};
                   CREATE TABLE points(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,u text NOT NULL,d text NOT NULL,t bigint NOT NULL
                   {extra_col}{",acc int NOT NULL" if acc else ""},received_at timestamptz DEFAULT clock_timestamp(), payload {payload_type} NOT NULL
                   {",wire_payload text GENERATED ALWAYS AS (payload::text) STORED" if v == "dual" else ""});
                   CREATE UNIQUE INDEX dedup ON points(u,d,t,{lat},{lon}); CREATE INDEX last_id ON points(u,d,id DESC);
                   CREATE TABLE heads(u text,d text,id bigint REFERENCES points(id),t bigint {", hot text" if v == "text_heads" else ", hot jsonb" if hot else ""},PRIMARY KEY(u,d));
                   INSERT INTO points({cols}) SELECT {vals} FROM fixture WHERE i<={N} ORDER BY i;
                   INSERT INTO heads SELECT DISTINCT ON(u,d) u,d,id,t {",payload::jsonb" if hot else ""} FROM points ORDER BY u,d,t DESC;
                   VACUUM ANALYZE points; ANALYZE heads;""")
                if v == "text_heads":
                    sql(
                        f"UPDATE heads h SET hot={hot_value} FROM fixture f WHERE f.i=h.id; ANALYZE heads;"
                    )
                size = int(
                    sql(
                        "SELECT pg_total_relation_size('points') + pg_total_relation_size('heads')"
                    )
                )
                operations = {
                    "publish": f"""WITH point AS (INSERT INTO points({cols}) SELECT {vals} FROM fixture WHERE i=nextval_placeholder ON CONFLICT DO NOTHING RETURNING u,d,id,t {",payload::jsonb" if hot else ""})
                   INSERT INTO heads SELECT * FROM point ON CONFLICT(u,d) DO UPDATE SET id=excluded.id,t=excluded.t {",hot=excluded.hot" if hot else ""} WHERE heads.t<excluded.t;""".replace(
                        "nextval_placeholder", "(SELECT nextval('feed'))"
                    ),
                    "latest": f"SELECT ({wire})::jsonb - 'isorcv' || jsonb_build_object('username',p.u,'device',p.d,'topic','owntracks/'||p.u||'/'||p.d) FROM heads h JOIN points p USING(id);",
                    "history": f"SELECT {wire} FROM points WHERE u='bench' AND d='d3' AND t BETWEEN 1700000001 AND 1700004800 ORDER BY id;",
                    "bbox": f"SELECT count(*) FROM points WHERE u='bench' AND d='d3' AND t BETWEEN 1700000001 AND 1700048000 AND {lat} BETWEEN 37.002 AND 37.006 AND {lon} BETWEEN -122.007 AND -122.001;",
                }
                # JSONB baseline uses the original payload directly for /last.
                if v in ("dual", "jsonb", "json_coords"):
                    operations["latest"] = operations["latest"].replace(
                        f"({wire})::jsonb", "payload"
                    )
                if hot:
                    operations["latest"] = (
                        operations["latest"]
                        .replace("(payload)::jsonb", "hot")
                        .replace("FROM heads h JOIN points p USING(id)", "FROM heads p")
                    )
                if v == "text_heads":
                    operations["latest"] = "SELECT hot FROM heads ORDER BY u,d;"
                    # Simulate a Go-rendered latest document with a prebuilt fixture column.
                    sql(
                        f"ALTER TABLE fixture ADD COLUMN IF NOT EXISTS head_wire text; UPDATE fixture f SET head_wire={hot_value} WHERE i>{N};"
                    )
                    operations["publish"] = (
                        operations["publish"]
                        .replace(
                            "RETURNING u,d,id,t ,payload::jsonb", "RETURNING u,d,id,t"
                        )
                        .replace(
                            "SELECT * FROM point",
                            "SELECT point.*, f.head_wire FROM point JOIN fixture f ON f.i=point.t-1700000000",
                        )
                    )
                # Qualify t for the join in reconstructed payloads.
                operations["latest"] = operations["latest"].replace(
                    "'tst',t,", "'tst',p.t,"
                )
                assert (
                    sql(
                        f"SELECT bool_and(({wire})::jsonb=f.wire::jsonb) FROM points p JOIN (SELECT i,wire FROM fixture) f ON i=p.id;"
                    )
                    == "t"
                )
                row = {"MiB": size / 1048576}
                for op, query in operations.items():
                    Path(tmp, "load.sql").write_text(query + "\n")
                    n = {"publish": 600, "latest": 1600, "history": 500, "bbox": 1000}[
                        op
                    ]
                    out = execdb(
                        "pgbench",
                        "-n",
                        "-U",
                        "postgres",
                        "-M",
                        "prepared",
                        "-c",
                        "8",
                        "-j",
                        "2",
                        "-t",
                        str(n),
                        "-f",
                        "/bench/load.sql",
                        "postgres",
                    )
                    assert "number of failed transactions: 0" in out, out
                    row[op] = float(re.search(r"^tps = ([\d.]+)", out, re.M)[1])
                assert sql(f"SELECT count(*) FROM points") == str(N + 4800)
                print(trial + 1, v, json.dumps(row), flush=True)
                results[v].append(row)
        for v, rows in results.items():
            print(
                "median",
                v,
                {k: round(statistics.median(r[k] for r in rows), 1) for k in rows[0]},
            )
    finally:
        run("docker", "stop", db)
