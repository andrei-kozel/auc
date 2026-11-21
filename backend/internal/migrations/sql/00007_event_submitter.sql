-- The user who submitted the command behind an event (M1 review H4.3). The idempotency map
-- is rebuilt from the log on load, keyed by (user, client_cmd_id); events a command emits
-- on the system's behalf (auto-extend, a lazy timer end) have no actor_id, so without this
-- column they were keyed apart from the rest of their command. NULL for events written
-- before it and for events without a client_cmd_id.

-- +goose Up
ALTER TABLE auction_events ADD COLUMN client_user_id uuid;

-- +goose Down
ALTER TABLE auction_events DROP COLUMN client_user_id;
