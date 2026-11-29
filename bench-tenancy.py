#!/usr/bin/env python3
"""Disposable PostgreSQL identity-layout benchmark. No project DB or real tracks."""

import json
import random
import re
import statistics
import subprocess as sp
import tempfile
from pathlib import Path

TENANTS, USERS, DEVICES, DEPTH = 16, 8, 3, 500
D = TENANTS * USERS * DEVICES
N = D * DEPTH
TRIALS = 3


def run(*cmd, **kwargs):
    out = sp.run(cmd, text=True, capture_output=True, **kwargs)
    if out.returncode:
        raise RuntimeError(out.stderr or out.stdout)
    return out.stdout.strip()


def bench(root, db):
    def execute(*cmd, **kw):
        return run("docker", "exec", "-i", db, *cmd, **kw)

    def sql(s):
        return execute(
            "psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", input=s
        )

    execute("sh", "-c", "until pg_isready -h 127.0.0.1; do sleep 1; done")
    print(sql("SELECT version(); SHOW synchronous_commit; SHOW fsync;"), flush=True)
    # All layouts start with the same identities and bytes. Tenant is known from auth;
    # user and device are incoming names, not cached database IDs.
    sql(f"""CREATE TABLE identity_fixture AS SELECT k, 1+k/{USERS * DEVICES} AS tenant,
      'person-'||(k/{DEVICES}%{USERS}) AS uname,'tracker-'||(k%{DEVICES}) AS dev FROM generate_series(0,{D - 1}) k;
      CREATE TABLE fixture AS SELECT i,f.*, 1700000000+i AS tst, 37.0+k*0.0001::float8 lat,
        -122.0-k*0.0001::float8 lon, json_build_object('_type','location','lat',37.0+k*0.0001,
        'lon',-122.0-k*0.0001,'tst',1700000000+i,'tid','BT','acc',5,'inregions',ARRAY[]::text[])::text wire
      FROM generate_series(1,{N + 4800}) i JOIN identity_fixture f ON k=(i-1)%{D};
      ALTER TABLE fixture ADD PRIMARY KEY(i); ANALYZE fixture;""")
    results = {}
    for trial in range(TRIALS):
        layouts = ["flat", "devices", "users_devices", "tenant_heads"]
        random.Random(23 + trial).shuffle(layouts)
        for layout in layouts:
            flat, users = layout == "flat", layout in ("users_devices", "tenant_heads")
            cached_tenant = layout == "tenant_heads"
            tables = (
                ["tenants", "points", "heads"]
                + ([] if flat else ["devices"])
                + (["users"] if users else [])
            )
            key = "tenant,uname,dev" if flat else "did"
            cols = (
                "tenant int REFERENCES tenants, uname text NOT NULL, dev text NOT NULL"
                if flat
                else "did bigint NOT NULL REFERENCES devices"
            )
            schema = """DROP SCHEMA IF EXISTS b CASCADE; CREATE SCHEMA b; SET search_path=b,public;
            CREATE TABLE tenants (id int PRIMARY KEY); INSERT INTO tenants SELECT DISTINCT tenant FROM identity_fixture;"""
            if users:
                schema += """CREATE TABLE users(uid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
                    tenant int NOT NULL REFERENCES tenants, uname text NOT NULL, UNIQUE(tenant,uname));
                    INSERT INTO users(tenant,uname) SELECT DISTINCT tenant,uname FROM identity_fixture;
                    CREATE TABLE devices(did bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,uid bigint NOT NULL REFERENCES users,
                    dev text NOT NULL, UNIQUE(uid,dev)); INSERT INTO devices(uid,dev) SELECT uid,dev FROM identity_fixture JOIN users USING(tenant,uname);"""
            elif not flat:
                schema += """CREATE TABLE devices(did bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,tenant int NOT NULL REFERENCES tenants,
                    uname text NOT NULL,dev text NOT NULL,UNIQUE(tenant,uname,dev)); INSERT INTO devices(tenant,uname,dev) SELECT tenant,uname,dev FROM identity_fixture;"""
            registry = "users JOIN devices USING(uid)" if users else "devices"
            identities = (
                "fixture"
                if flat
                else f"fixture JOIN ({registry}) AS r USING(tenant,uname,dev)"
                if users
                else "fixture JOIN devices USING(tenant,uname,dev)"
            )
            read_heads = (
                "heads"
                if flat
                else "heads JOIN devices USING(did)"
                + (" JOIN users USING(uid)" if users else "")
            )
            read_points = read_heads.replace("heads", "points", 1)
            fields = f"{key},tst,lat,lon,wire"
            if cached_tenant:
                schema += """ALTER TABLE users ADD UNIQUE(tenant,uid);
                 ALTER TABLE devices ADD COLUMN tenant int;
                 UPDATE devices SET tenant=users.tenant FROM users WHERE devices.uid=users.uid;
                 ALTER TABLE devices ALTER COLUMN tenant SET NOT NULL;
                 ALTER TABLE devices ADD FOREIGN KEY(tenant,uid) REFERENCES users(tenant,uid), ADD UNIQUE(tenant,did);"""
                identities = "fixture JOIN (users JOIN devices USING(tenant,uid)) AS r USING(tenant,uname,dev)"
                read_heads = (
                    "heads JOIN devices USING(tenant,did) JOIN users USING(tenant,uid)"
                )
                read_points = (
                    "points JOIN devices USING(did) JOIN users USING(tenant,uid)"
                )
            head_cols = cols + (
                ",tenant int NOT NULL, FOREIGN KEY(tenant,did) REFERENCES devices(tenant,did)"
                if cached_tenant
                else ""
            )
            schema += f"""CREATE TABLE points(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,{cols},tst bigint NOT NULL,
             lat float8 NOT NULL,lon float8 NOT NULL,wire text NOT NULL,UNIQUE({key},tst,lat,lon));
             CREATE TABLE heads({head_cols},id bigint REFERENCES points,tst bigint NOT NULL,wire text NOT NULL,PRIMARY KEY({key}));
             INSERT INTO points({fields}) SELECT {fields} FROM {identities} WHERE i<={N} ORDER BY i;
             INSERT INTO heads SELECT DISTINCT ON ({key}) {key},{"tenant," if cached_tenant else ""}id,tst,wire FROM points {"JOIN devices USING(did)" if cached_tenant else ""} ORDER BY {key},tst DESC;
             {"CREATE INDEX heads_tenant ON heads(tenant,did);" if cached_tenant else ""}
             CREATE SEQUENCE feed START {N + 1};"""
            sql(schema + ";".join(f"VACUUM ANALYZE {t}" for t in tables) + ";")

            def check(q):
                return sql("SET search_path=b,public;" + q)

            size = float(
                check(
                    "SELECT ("
                    + "+".join(f"pg_total_relation_size('{t}')" for t in tables)
                    + ")/1048576.0"
                )
            )
            # Same logical results, not just successful SQL statements.
            for tenant in (1, TENANTS):
                assert (
                    check(
                        f"SELECT count(*),min(tst) FROM {read_points} WHERE tenant={tenant} AND uname='person-0' AND dev='tracker-0'"
                    )
                    == f"{DEPTH}|{1700000001 + (tenant - 1) * USERS * DEVICES}"
                )
                assert (
                    int(
                        check(
                            f"SELECT count(*) FROM {read_heads} WHERE tenant={tenant}"
                        )
                    )
                    == USERS * DEVICES
                )
            scope = "tenant=:tenant AND uname='person-'||:usr AND dev='tracker-'||:dev"
            bindings = f"\\set tenant random(1,{TENANTS})\n\\set usr random(0,{USERS - 1})\n\\set dev random(0,{DEVICES - 1})\n"
            ops = {
                "publish": (
                    600,
                    f"""WITH p AS (INSERT INTO points({fields}) SELECT {fields} FROM {identities}
                  WHERE i=(SELECT nextval('feed')) ON CONFLICT DO NOTHING RETURNING {key},id,tst,wire)
                  INSERT INTO heads SELECT * FROM p ON CONFLICT({key}) DO UPDATE SET id=excluded.id,tst=excluded.tst,wire=excluded.wire WHERE heads.tst<excluded.tst;""",
                ),
                "latest": (
                    1800,
                    f"SELECT wire FROM {read_heads} WHERE tenant=:tenant ORDER BY uname,dev;",
                ),
                "history": (
                    600,
                    f"SELECT wire FROM {read_points} WHERE {scope} AND tst>1700000000 AND tst<1700000000+{D * 200 + 1} ORDER BY tst;",
                ),
                "list_users": (
                    1800,
                    "SELECT DISTINCT uname FROM "
                    + ("users" if users else "devices" if not flat else "heads")
                    + " WHERE tenant=:tenant ORDER BY uname;",
                ),
            }
            if cached_tenant:
                count, query = ops["publish"]
                ops["publish"] = (
                    count,
                    query.replace(
                        "SELECT * FROM p ON CONFLICT",
                        "SELECT did,tenant,p.id,p.tst,p.wire FROM p JOIN devices USING(did) ON CONFLICT",
                    ),
                )
                # Same set of latest reports; recorder does not promise name ordering.
                ops["latest"] = (
                    1800,
                    "SELECT wire FROM heads WHERE tenant=:tenant ORDER BY did;",
                )
            row = {"MiB": size}
            for op, (n, q) in ops.items():
                (root / "load.sql").write_text(bindings + q + "\n")
                out = execute(
                    "env",
                    "PGOPTIONS=-csearch_path=b,public",
                    "pgbench",
                    "-n",
                    "-U",
                    "postgres",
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
                    "/bench/load.sql",
                    "postgres",
                )
                assert "number of failed transactions: 0" in out, out
                row[op] = float(re.search(r"^tps = ([\d.]+)", out, re.M)[1])
            assert int(check("SELECT count(*) FROM points")) == N + 4800
            assert (
                check(f"SELECT count(*) FROM {read_heads} WHERE tst <= 1700000000+{N}")
                == "0"
            )
            print(trial + 1, layout, json.dumps(row), flush=True)
            results.setdefault(layout, []).append(row)
    for name, rows in sorted(results.items()):
        print(
            "median",
            name,
            {k: round(statistics.median(r[k] for r in rows), 1) for k in rows[0]},
        )


with tempfile.TemporaryDirectory() as tmp:
    db = run(
        "docker",
        "run",
        "--rm",
        "-d",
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
    try:
        bench(Path(tmp), db)
    finally:
        run("docker", "stop", db)
