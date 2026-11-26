-- +goose Up
-- Imported users keep their identity and history but cannot log in until provisioned.
ALTER TABLE users ADD COLUMN token_digest bytea CHECK (octet_length(token_digest) = 32);
DROP FUNCTION recorder_device(text,text);

-- +goose StatementBegin
CREATE FUNCTION recorder_device(uid bigint, device_name text) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE did bigint;
BEGIN
 SELECT id INTO did FROM devices WHERE user_id=uid AND name=device_name;
 IF FOUND THEN RETURN did; END IF;
 INSERT INTO devices(user_id,name) VALUES(uid,device_name) ON CONFLICT DO NOTHING;
 SELECT id INTO STRICT did FROM devices WHERE user_id=uid AND name=device_name;
 RETURN did;
END; $$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION recorder_device(bigint,text);
ALTER TABLE users DROP COLUMN token_digest;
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
