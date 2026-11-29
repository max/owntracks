-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY locations_history_seek ON locations (device_id, tst DESC, id DESC);

-- +goose Down
DROP INDEX CONCURRENTLY locations_history_seek;
