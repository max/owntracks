-- +goose Up
ALTER TABLE locations ADD COLUMN wire_payload text GENERATED ALWAYS AS (payload::text) STORED;

-- +goose Down
ALTER TABLE locations DROP COLUMN wire_payload;
