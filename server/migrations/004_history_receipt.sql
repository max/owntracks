-- +goose Up
UPDATE locations SET payload = payload || jsonb_build_object('isorcv', payload->'isotst');

-- +goose Down
UPDATE locations SET payload = payload - 'isorcv';
