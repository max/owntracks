-- +goose Up
ALTER TABLE latest ADD COLUMN tst bigint;

-- On a timestamp tie, Recorder keeps the first report for that timestamp.
UPDATE latest AS head
SET id = point.id, tst = point.tst
FROM (
    SELECT DISTINCT ON (username, device) username, device, id, tst
    FROM locations
    ORDER BY username, device, tst DESC, id ASC
) AS point
WHERE head.username = point.username AND head.device = point.device;

ALTER TABLE latest ALTER COLUMN tst SET NOT NULL;

-- +goose Down
ALTER TABLE latest DROP COLUMN tst;
UPDATE latest AS head
SET id = point.id
FROM (
    SELECT username, device, max(id) AS id
    FROM locations GROUP BY username, device
) AS point
WHERE head.username = point.username AND head.device = point.device;
