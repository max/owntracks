#!/usr/bin/env python3
"""Flat names vs users/devices: matched PostgreSQL workloads; no tenant layer."""

from pathlib import Path
from tempfile import TemporaryDirectory
import re
import statistics
import subprocess


def run(*args, **opts):
    return subprocess.run(
        args, text=True, check=True, stdout=subprocess.PIPE, **opts
    ).stdout.strip()


with TemporaryDirectory() as tmp:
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

    def cmd(*args, **opts):
        return run("docker", "exec", "-i", db, *args, **opts)

    def sql(s):
        return cmd("psql", "-v", "ON_ERROR_STOP=1", "-XqAt", "-U", "postgres", input=s)

    try:
        cmd("sh", "-c", "until pg_isready -h 127.0.0.1; do sleep 1; done")
        sql("""CREATE TABLE fixture AS SELECT i, 'user-'||((i-1)/3%128) username,'phone-'||((i-1)%3) device,
            (1700000000+i)::bigint tst, (37+(i%997)*0.0001)::float8 lat, -122::float8 lon,
            json_build_object('_type','location','lat',37+(i%997)*0.0001,'lon',-122,'tst',1700000000+i,'acc',5,'tid','BT')::text wire
            FROM generate_series(1,196800) i; ALTER TABLE fixture ADD PRIMARY KEY(i); ANALYZE fixture;""")
        stats = {"flat": [], "normalized": []}
        for trial in range(3):
            for layout in list(stats)[:: 1 if trial % 2 == 0 else -1]:
                flat = layout == "flat"
                key = "username,device" if flat else "device_id"
                if flat:
                    setup = """CREATE TABLE locations(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,username text NOT NULL,device text NOT NULL,
                        tst bigint NOT NULL,lat float8 NOT NULL CHECK(lat BETWEEN -90 AND 90),lon float8 NOT NULL CHECK(lon BETWEEN -180 AND 180),
                        received_at timestamptz NOT NULL DEFAULT clock_timestamp(),history_json text NOT NULL, UNIQUE(username,device,tst,lat,lon));
                        CREATE TABLE latest(username text,device text,id bigint NOT NULL REFERENCES locations,tst bigint NOT NULL,latest_json text NOT NULL,PRIMARY KEY(username,device));"""
                else:
                    migrations = Path(__file__).resolve().parent / "recorder/migrations"
                    setup = "\n".join(
                        p.read_text().split("-- +goose Down")[0]
                        for p in sorted(migrations.glob("*.sql"))
                    )
                    setup += """INSERT INTO users(username) SELECT DISTINCT username FROM fixture;
                        INSERT INTO devices(user_id,name) SELECT DISTINCT u.id,f.device FROM fixture f JOIN users u USING(username);"""
                joins = (
                    ""
                    if flat
                    else "JOIN users u USING(username) JOIN devices d ON d.user_id=u.id AND d.name=f.device"
                )
                seedkey = key if flat else "d.id"
                sql(f"""DROP SCHEMA IF EXISTS b CASCADE; CREATE SCHEMA b; SET search_path=b,public; {setup}
                    INSERT INTO locations({key},tst,lat,lon,history_json) SELECT {seedkey},tst,lat,lon,wire FROM fixture f {joins} WHERE i<=192000 ORDER BY i;
                    INSERT INTO latest({key},id,tst,latest_json) SELECT DISTINCT ON({key}) {key},id,tst,history_json FROM locations ORDER BY {key},tst DESC;
                    CREATE SEQUENCE feed START 192001; VACUUM ANALYZE locations; ANALYZE latest;""")
                size = (
                    int(
                        sql(
                            "SELECT sum(pg_total_relation_size(oid)) FROM pg_class WHERE relnamespace='b'::regnamespace AND relkind='r'"
                        )
                    )
                    / 1048576
                )
                source = (
                    "SELECT "
                    + (
                        "username,device"
                        if flat
                        else "recorder_device((SELECT id FROM users WHERE users.username=fixture.username),device)"
                    )
                    + ",tst,lat,lon,wire FROM fixture WHERE i=(SELECT nextval('feed'))"
                )
                read = (
                    ""
                    if flat
                    else " JOIN devices d ON d.id=x.device_id JOIN users u ON u.id=d.user_id"
                )
                dev = "device" if flat else "d.name"
                ops = {
                    "publish": (
                        600,
                        f"""WITH point AS (INSERT INTO locations({key},tst,lat,lon,history_json) {source} ON CONFLICT DO NOTHING RETURNING {key},id,tst,history_json)
                    INSERT INTO latest({key},id,tst,latest_json) SELECT * FROM point ON CONFLICT({key}) DO UPDATE SET id=excluded.id,tst=excluded.tst,latest_json=excluded.latest_json WHERE latest.tst<excluded.tst;""",
                    ),
                    "latest": (
                        2000,
                        f"SELECT latest_json FROM latest x {read} WHERE username='user-'||:u ORDER BY {dev};",
                    ),
                    "history": (
                        800,
                        f"SELECT history_json FROM locations x {read} WHERE username='user-'||:u AND {dev}='phone-'||:d AND tst BETWEEN 1700000001 AND 1700076800 ORDER BY x.id;",
                    ),
                    "devices": (
                        2000,
                        "SELECT "
                        + (
                            "device FROM latest"
                            if flat
                            else "d.name FROM devices d JOIN users u ON u.id=d.user_id"
                        )
                        + " WHERE username='user-'||:u ORDER BY 1;",
                    ),
                }
                row = {"MiB": size}
                for op, (n, q) in ops.items():
                    Path(tmp, "op.sql").write_text(
                        "\\set u random(0,127)\n\\set d random(0,2)\n" + q + "\n"
                    )
                    out = cmd(
                        "env",
                        "PGOPTIONS=-csearch_path=b,public",
                        "pgbench",
                        "-U",
                        "postgres",
                        "-n",
                        "-M",
                        "prepared",
                        "--random-seed=2718",
                        "-c",
                        "8",
                        "-j",
                        "2",
                        "-t",
                        str(n),
                        "-f",
                        "/bench/op.sql",
                        "postgres",
                    )
                    assert "number of failed transactions: 0" in out, out
                    row[op] = float(re.search(r"^tps = ([\d.]+)", out, re.M)[1])
                assert (
                    sql(
                        "SET search_path=b,public;SELECT count(*) FROM locations; SELECT count(*) FROM latest WHERE tst>1700192000;"
                    )
                    == "196800\n384"
                )
                stats[layout].append(row)
                print(trial + 1, layout, row, flush=True)
        for k, rows in stats.items():
            print(
                "median",
                k,
                {m: round(statistics.median(r[m] for r in rows), 1) for m in rows[0]},
            )
    finally:
        run("docker", "stop", db)
