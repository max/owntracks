-- +goose Up
CREATE TABLE users (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, username text NOT NULL UNIQUE);
CREATE TABLE devices (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, user_id bigint NOT NULL REFERENCES users, name text NOT NULL, UNIQUE(user_id,name));
INSERT INTO users(username) SELECT DISTINCT username FROM locations;
INSERT INTO devices(user_id,name) SELECT DISTINCT u.id,l.device FROM locations l JOIN users u USING(username);
ALTER TABLE locations ADD COLUMN device_id bigint REFERENCES devices;
UPDATE locations l SET device_id=d.id FROM devices d JOIN users u ON u.id=d.user_id WHERE u.username=l.username AND d.name=l.device;
ALTER TABLE locations ALTER COLUMN device_id SET NOT NULL;
ALTER TABLE latest ADD COLUMN device_id bigint REFERENCES devices, ADD COLUMN latest_json text;
UPDATE latest h SET device_id=l.device_id,latest_json=((l.payload-'isorcv') || jsonb_build_object('username',h.username,'device',h.device,'topic','owntracks/'||h.username||'/'||h.device))::text FROM locations l WHERE h.id=l.id;
ALTER TABLE latest DROP COLUMN username, DROP COLUMN device, ALTER COLUMN latest_json SET NOT NULL, ADD PRIMARY KEY(device_id);
ALTER TABLE locations DROP COLUMN username, DROP COLUMN device, ALTER COLUMN wire_payload DROP EXPRESSION, DROP COLUMN payload, ADD UNIQUE(device_id,tst,lat,lon);
ALTER TABLE locations RENAME COLUMN wire_payload TO history_json;
ALTER TABLE locations ALTER COLUMN history_json SET NOT NULL;

-- Resolve existing identities without writing or locking a registry row for every fix.
-- Under READ COMMITTED the SELECT after a conflicting insert sees the concurrent winner.
-- +goose StatementBegin
CREATE FUNCTION recorder_device(account text, device_name text) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE uid bigint; did bigint;
BEGIN
 SELECT d.id INTO did FROM devices d JOIN users u ON u.id=d.user_id WHERE u.username=account AND d.name=device_name;
 IF FOUND THEN RETURN did; END IF;
 INSERT INTO users(username) VALUES(account) ON CONFLICT DO NOTHING;
 SELECT id INTO STRICT uid FROM users WHERE username=account;
 INSERT INTO devices(user_id,name) VALUES(uid,device_name) ON CONFLICT DO NOTHING;
 SELECT id INTO STRICT did FROM devices WHERE user_id=uid AND name=device_name;
 RETURN did;
END; $$;
-- +goose StatementEnd

-- +goose Down
-- History may now contain JSON strings that cannot be represented in jsonb. Fail
-- transactionally rather than silently modifying such reports during downgrade.
DROP FUNCTION recorder_device(text,text);
ALTER TABLE locations ADD COLUMN username text, ADD COLUMN device text, ADD COLUMN payload jsonb;
UPDATE locations l SET username=u.username,device=d.name,payload=l.history_json::jsonb FROM devices d JOIN users u ON u.id=d.user_id WHERE d.id=l.device_id;
ALTER TABLE latest ADD COLUMN username text, ADD COLUMN device text;
UPDATE latest h SET username=l.username,device=l.device FROM locations l WHERE l.id=h.id;
ALTER TABLE latest DROP COLUMN device_id, DROP COLUMN latest_json, ADD PRIMARY KEY(username,device);
ALTER TABLE locations DROP COLUMN device_id, DROP COLUMN history_json, ALTER COLUMN username SET NOT NULL, ALTER COLUMN device SET NOT NULL, ALTER COLUMN payload SET NOT NULL, ADD UNIQUE(username,device,tst,lat,lon), ADD COLUMN wire_payload text GENERATED ALWAYS AS (payload::text) STORED;
CREATE INDEX locations_latest ON locations(username,device,id DESC);
DROP TABLE devices, users;
