# Make `recorder/` the Go project

**Status: implemented locally.** This is a directory and entry-point change, not a deployment or a rewrite of the API. The new Go project owns the name `recorder`; the old Fly project moves to the top-level sibling **`recorder-legacy/`**.

## Target layout

```text
owntracks/
├── recorder/                     # Go module: github.com/max/owntracks/recorder
│   ├── main.go                   # Execute the root command and set the process exit status
│   ├── cmd/                      # Cobra command package, not a separate executable
│   │   ├── root.go               # Register serve and user
│   │   ├── serve.go              # Open the standalone HTTP listener
│   │   └── user.go               # User creation and token rotation commands
│   ├── go.mod
│   ├── go.sum
│   ├── internal/recorder/
│   │   ├── app.go                # Fiber routes and connection pool configuration
│   │   ├── auth.go               # Resolve the authenticated account for each request
│   │   ├── publish.go            # Validate, render, and atomically record a fix
│   │   ├── reads.go              # Latest, history, listings, and field projection
│   │   └── users.go              # Issue and rotate user tokens in PostgreSQL
│   ├── api/
│   │   ├── index.go              # Vercel HTTP entry point, no listening socket
│   │   └── index_test.go         # Adapter contract tests
│   ├── migrations/               # Existing numbered Goose SQL files
│   ├── Dockerfile                # Builds the recorder binary and migration image
│   └── vercel.json               # Routes requests to api/index.go
├── recorder-legacy/
│   └── fly.toml                  # Existing Fly deployment of upstream C Recorder
├── broker/                       # Broker for the legacy MQTT stack
├── frontend/                     # Web UI shared by both local stacks
├── compose.go.yml                # Go Recorder, PostgreSQL, Goose, and frontend
├── docker-compose.yml            # Legacy stack / compatibility oracle
├── docs/
└── …                             # Benchmarks and verification scripts stay at root
```

## Why the executable belongs at the module root

There is one binary, `recorder`. `serve`, `user create`, and `user rotate` are commands of that binary, not separately built programs. From `recorder/`, `go build .` should produce `./recorder`, and `go run . user --help` should work without knowing a `cmd/` path. Keep `serve` as the default so existing container invocations still work. The `cmd/` package owns the command tree; the module root remains the build target.

## Runtime boundaries

Keep one application package instead of separate service and repository packages. Each route uses one or a few PostgreSQL statements. Moving them behind interfaces would leave the same database rules in place and add another call to trace. Split the package by what each request does: authenticate, publish a fix, or read it back.

- The standalone command owns its pool. It stops accepting connections and lets Fiber drain when it receives SIGTERM or SIGINT, then closes the pool.
- The Vercel adapter owns a pool for the lifetime of the warm instance. It rewrites a copy of the incoming URL and passes the request to the same Fiber routes. It does not start Cobra or open a listener.
- HTTP authentication resolves one principal with an account ID and name. SQL scopes reads and writes by that ID. Use the name for the canonical latest topic, not to choose an account.
- PostgreSQL owns replay deduplication and latest ordering. Keep history insertion and latest advancement in one statement. Goose owns schema changes and runs separately, before HTTP startup.
- The admin CLI opens a short-lived pool to create or rotate a token. The HTTP app does not own that lifecycle.

## Move sequence

1. Move the current `recorder/` to `recorder-legacy/` **first**. Preserve `fly.toml` and its app name, upstream image, region, and volume mount unchanged. There should be no legacy `fly.toml` in the new Go module. This changes a local path only; it does not move the Fly volume, copy history, or deploy anything. The upstream source checkout used for comparison stays where it is.
2. Move `server/` to `recorder/`. Move `cmd/server/main.go` to `recorder/main.go` and remove the empty `cmd/server/` hierarchy. Rename the Go module from `github.com/max/owntracks/server` to `github.com/max/owntracks/recorder` and update internal imports.
3. Update the Dockerfile to build `.` rather than `./cmd/server`, keeping the installed executable named `recorder`. Point both Go-service and migration build contexts in `compose.go.yml` at `./recorder`. Keep Compose service names, ports, and volumes stable; they need not match the source directory name.
4. Update `bench-users.py`'s migration discovery, documentation links, and any scripts or CI settings that reference the old paths. Use `recorder/` as the Vercel project root. For any future legacy Fly operation, use `recorder-legacy/fly.toml` explicitly.
5. Preserve HTTP routes, Basic Auth and token semantics, migration numbers and SQL, and the existing benchmark workload. Keep unrelated code changes out of the move so it is easy to review.

## Acceptance checks

- **Go and CLI:** From `recorder/`, run `go test -race ./...`, `golangci-lint run ./...`, `go build .`, and `./recorder user --help`. Don't commit the locally built binary.
- **Docker and migrations:** Build the server and migration targets using `docker compose -p owntracks-go -f compose.go.yml build server migrate`. Verify a clean database migrates and an already-current one has no pending migrations. Do not delete the running stack's volumes.
- **Compatibility and performance:** Run `./compare-recorders.sh --requests 4800` against the rebuilt images. Confirm user creation, rotation, isolation, and Recorder contract checks pass; investigate any repeatable performance change from a path-only refactor.
- **iOS and frontend:** Run `./verify-go-local.sh` and verify a fresh simulator report reaches PostgreSQL, a replay is deduplicated, and the web marker renders.
- **Deployment paths:** Run Vercel adapter tests with a disposable database and test token. Check both Compose configurations and search for stale `server/`, `cmd/server`, and old Fly-config references. No production deployment is required for the rename.
