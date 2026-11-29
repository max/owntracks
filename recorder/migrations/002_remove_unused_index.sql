-- +goose Up
DROP INDEX locations_history;

-- +goose Down
CREATE INDEX locations_history ON locations (username, device, received_at, id);
