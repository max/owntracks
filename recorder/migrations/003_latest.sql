-- +goose Up
CREATE TABLE latest (
    username text NOT NULL,
    device text NOT NULL,
    id bigint NOT NULL REFERENCES locations(id),
    PRIMARY KEY (username, device)
);
INSERT INTO latest
SELECT DISTINCT ON (username, device) username, device, id
FROM locations ORDER BY username, device, id DESC;

-- +goose Down
DROP TABLE latest;
