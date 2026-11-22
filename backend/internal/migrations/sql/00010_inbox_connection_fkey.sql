-- M3 review L8: 00009 declared inbox.connection_id twice as a foreign key: inline
-- (REFERENCES integration_connections (id) ON DELETE SET NULL) and as
-- inbox_connection_same_streamer_fkey (streamer_id, connection_id), which also checks that the
-- connection is the streamer's and nulls connection_id on delete. The inline one adds nothing
-- but a second check on every insert and a second scan on every disconnect.

-- +goose Up
ALTER TABLE inbox DROP CONSTRAINT inbox_connection_id_fkey;

-- +goose Down
ALTER TABLE inbox ADD CONSTRAINT inbox_connection_id_fkey
    FOREIGN KEY (connection_id) REFERENCES integration_connections (id) ON DELETE SET NULL;
