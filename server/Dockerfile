FROM golang:1.26.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/recorder ./cmd/server

FROM golang:1.26.5 AS goose
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOBIN=/out go install -tags='no_clickhouse no_libsql no_mssql no_mysql no_sqlite3 no_vertica no_ydb' github.com/pressly/goose/v3/cmd/goose@v3.30.1
WORKDIR /migrations
COPY migrations .
ENTRYPOINT ["/out/goose"]

FROM alpine:3.24 AS recorder
RUN apk add --no-cache ca-certificates
COPY --from=build /out/recorder /usr/local/bin/recorder
USER 65534:65534
EXPOSE 8083
ENTRYPOINT ["/usr/local/bin/recorder"]
