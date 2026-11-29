-- +goose Up
CREATE TABLE locations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username text NOT NULL,
    device text NOT NULL,
    tst bigint NOT NULL,
    lat double precision NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon double precision NOT NULL CHECK (lon BETWEEN -180 AND 180),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    payload jsonb NOT NULL,
    UNIQUE (username, device, tst, lat, lon)
);
CREATE INDEX locations_latest ON locations (username, device, id DESC);
CREATE INDEX locations_history ON locations (username, device, received_at, id);

-- +goose Down
DROP TABLE locations;
