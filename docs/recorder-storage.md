# Recorder storage: users, devices, and locations

One PostgreSQL database serves many users. Each user owns devices; a device belongs to exactly one user. There is no tenant, organization, or sharing layer. Alice’s `phone` and Bob’s `phone` have distinct device IDs. See [migration 007](../recorder/migrations/007_users_devices.sql) and the [iOS field provenance dictionary](location-field-provenance.md) for the precise handset sources, units, and omission rules.

## Field dictionary (implemented schema)

| Table.column | Type | Purpose |
|---|---|---|
| `users.id` | bigint identity, primary key | Stable database identity for one account. |
| `users.username` | text, unique | Account name matched to the authenticated principal. Not a device label. |
| `users.token_digest` | nullable bytea, 32 bytes | SHA-256 of the CLI-generated random token. NULL means this account cannot authenticate. |
| `devices.id` | bigint identity, primary key | Compact device key carried by history and latest rows. |
| `devices.user_id` | bigint → users.id | The owner. Moving an existing device to another account would move access to its history; there is no reassignment API. |
| `devices.name` | text | Client-selected name; unique with `user_id`, not globally. `tid` is not this key. |
| `locations.id` | bigint identity, primary key | Internal history-row identity, not the time of the fix. |
| `locations.device_id` | bigint → devices.id | Which device produced the report. Join through the device for ownership. |
| `locations.tst` | bigint | Device fix time in Unix seconds; time-range filters and latest ordering. |
| `locations.lat`, `locations.lon` | double precision | Coordinates in degrees; latitude constrained to ±90, longitude to ±180. Native for filtering and deduplication. |
| `locations.received_at` | timestamptz | Database clock at insertion. A delayed fix retains its old `tst`; a duplicate does not update receipt time. |
| `locations.history_json` | text | Validated and enriched JSON object for the history API. It is not the original request bytes. Go validates and renders new documents. |
| `latest.device_id` | bigint → devices.id, primary key | One current map entry per device. |
| `latest.id` | bigint → locations.id | Which accepted history row supplies this entry. Not a separate latest-row sequence. |
| `latest.tst` | bigint | Prevents a stale offline replay from replacing a newer point. A timestamp tie keeps the first accepted latest entry. |
| `latest.latest_json` | text | Ready-to-return latest object, with canonical `username`, `device`, `topic`, and no `isorcv`. This duplicate document is stored once per device, not per history row. |

The `(device_id,tst,lat,lon)` unique key ignores exact fix replays; another coordinate at the same second is a separate history point. An atomic SQL statement inserts history and conditionally updates latest. `recorder_device` takes the authenticated user ID and device name. First publish can register a device but cannot create a user.

### What stays in the documents

| JSON keys | Purpose |
|---|---|
| `_type`, `tst`, `lat`, `lon` | Location discriminator and fix. The latter three deliberately repeat native columns so history can be returned without reconstructing JSON. |
| `tid`, `t`, `created_at` | Display tracker label, publication trigger, optional client-side report creation time. |
| `acc`, `alt`, `vac`, `vel`, `cog`, `p` | Horizontal accuracy, altitude, vertical accuracy, speed, course, and pressure. Omission is different from zero. |
| `motionactivities`, `m` | Apple-classified device motion flags, and OwnTracks monitoring mode, respectively. |
| `conn`, `ssid`, `bssid`, `batt`, `bs` | Network type, Wi-Fi network and access point, battery percentage and state. |
| `inregions`, `inrids`, `poi`, `tag`, `image`, `imagename` | Client region names and IDs; optional place annotation, tag, attachment and name. |
| `_http`, `ghash`, `isotst`, `disptst`, `isorcv` | Server enrichment: HTTP marker, geohash, timestamp strings. `isorcv` currently mirrors fix time, **not** DB receipt time. |
| `topic`, `username`, `device`, extensions | History retains submitted fields; latest overrides identity from the authenticated account and device. Unknown optional keys survive. |

There is no JSONB copy or GIN index in the migrated layout. Text also preserves JSON-escaped NUL in optional values without PostgreSQL needing to convert it to a JSONB string. Use native fields to query, not repeated parsing of `history_json`.

## Access and migration

Run Goose up through [008](../recorder/migrations/008_user_tokens.sql) first. The `recorder` binary defaults to `serve` and also provides two admin commands (both use `DATABASE_URL`):

```sh
recorder user create alice  # new username; fails if already present
recorder user rotate alice  # existing username; replaces token immediately
```

Each successful command prints the new random 256-bit token to stdout **once**. Store it securely and use it as Alice’s Basic Auth password in the app; use HTTPS. Neither command accepts human-chosen passwords. For local Compose, prefix the command with `docker compose -p owntracks-go -f compose.go.yml exec -T server`. `recorder serve` needs to read credentials, not modify them; run the admin CLI separately with DB credentials authorized to insert/update `users` in production (including for a Vercel deployment).

PostgreSQL is the only source of logins. Migration 008 preserves existing users and history but leaves their token digests NULL. Use `rotate` to provision those users; use `create` for old environment-only accounts not present in the database. The old environment passwords are not accepted. Coordinate the cutover and update clients: stock iOS drops a queued report on `401`. For later rotations, update all devices using that user. New requests check the digest against PostgreSQL, so rotation requires no restart. An unavailable DB returns `503`, not `401`. Reads are scoped by authenticated user ID in SQL; there is no cross-account sharing or row-level security.

Migration 007 backfills identities, links existing history by device ID, and renders existing latest documents before removing the old columns. Coordinate migration and binary rollout: old binaries do not understand the new schema. Downgrade to JSONB fails transactionally if a new document cannot be represented there. The local upgrade preserved all 20 pre-existing points before the simulator test.

## No-tenant ablation

`python3 bench-users.py` compares flat `(username,device)` keys against the normalized schema, holding the text-document strategy constant. PostgreSQL 18, disposable 2-CPU/1-GiB container, 8 clients, 128 users × 3 devices × 500 seeded points = 192,000. Usernames are globally unique, and device names repeat across users. Each trial adds 4,800 reports to existing devices. Queries start with names, not cached IDs. The latest read returns three points; history returns 200. Medians of three trials; transactions/sec, **not HTTP req/s**:

| Layout | Tables + indexes before writes | Publish | Latest | History | List devices |
|---|---:|---:|---:|---:|---:|
| Flat | 58.2 MiB | 17,278 | 51,821 | 11,763 | 49,439 |
| Users + devices | 54.4 MiB | 14,684 | 32,514 | 11,093 | 38,075 |

Normalization used about 6.5% less space but **did not win throughput** here. For this workload it buys unambiguous ownership and compact history keys, not free performance. These trials use short names, warm data, existing identities, and no cloud network. They do not measure account provisioning bursts or production PlanetScale latency.

In a separate `./compare-recorders.sh --requests 4800` HTTP run, upstream vs Go p95 (ms) was publish **2.43 / 2.62**, latest **2.90 / 2.27**, history **10.22 / 4.98**, list **2.08 / 2.08**, version **2.03 / 2.02**. Publish still misses parity (4,818 vs 4,291 req/s). Contract checks exercised both prepared and unprepared pgx execution, including same-name devices owned by different users, filtered reads, conflicting publish identities, escaped NUL, and duplicate replay. The stock iOS HTTP → PostgreSQL → rendered web marker check passed locally.
