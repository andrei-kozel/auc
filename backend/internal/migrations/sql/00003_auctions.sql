-- Live auction core (M1). No viewer personal data in these tables: events and snapshots carry
-- participant ids and bid ids only (ADR-0004, ADR-0013).

-- +goose Up
CREATE TABLE auctions (
    id            uuid PRIMARY KEY,                       -- UUIDv7
    streamer_id   uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    name          text NOT NULL CONSTRAINT auctions_name_len CHECK (char_length(name) BETWEEN 1 AND 100),
    type          text NOT NULL CONSTRAINT auctions_type_format CHECK (
                      type IN ('games','movies','series','anime','videos','other')
                      OR type ~ '^custom:[a-z0-9-]{1,40}$'),
    type_label    text NOT NULL DEFAULT '' CONSTRAINT auctions_type_label_len CHECK (char_length(type_label) <= 40),
    status        text NOT NULL DEFAULT 'live' CONSTRAINT auctions_status_check CHECK (status IN ('live','ended')),
    created_at    timestamptz NOT NULL,
    ended_at      timestamptz,
    end_method    text CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none')),
    winner_lot_id uuid,
    winner_name   text,                                   -- lot name (streamer data, not viewer data)
    winner_total  bigint,
    lot_count     integer,                                -- filled when ended
    bid_count     integer,
    total         bigint,
    final_seq     bigint,
    CONSTRAINT auctions_ended_consistent CHECK (
        (status = 'ended') = (ended_at IS NOT NULL AND end_method IS NOT NULL AND final_seq IS NOT NULL))
);
-- M1-12 and SPEC "Plans": one live auction per streamer on every plan (ADR-0012, revised).
CREATE UNIQUE INDEX auctions_one_live_per_streamer ON auctions (streamer_id) WHERE status = 'live';
CREATE INDEX auctions_ended_idx ON auctions (streamer_id, ended_at DESC, id DESC) WHERE status = 'ended';

-- Append-only event log (ADR-0004). data = the domain Event as JSON (envelope + payload).
CREATE TABLE auction_events (
    auction_id    uuid NOT NULL REFERENCES auctions (id) ON DELETE CASCADE,
    seq           bigint NOT NULL CONSTRAINT auction_events_seq_positive CHECK (seq > 0),
    type          text NOT NULL,
    at            timestamptz NOT NULL,
    actor_kind    text NOT NULL,
    actor_id      uuid,                                   -- NULL for system
    causation     bigint,
    client_cmd_id text CONSTRAINT auction_events_cmd_id_len CHECK (char_length(client_cmd_id) <= 64),
    touches       text[] NOT NULL DEFAULT '{}',           -- EntityRef.String()
    data          jsonb NOT NULL,
    PRIMARY KEY (auction_id, seq)
);
CREATE INDEX auction_events_actor_idx ON auction_events (auction_id, actor_id, seq);

CREATE TABLE auction_snapshots (
    auction_id uuid NOT NULL REFERENCES auctions (id) ON DELETE CASCADE,
    seq        bigint NOT NULL,
    v          smallint NOT NULL,                         -- snapshot format version, 1
    state      jsonb NOT NULL,                            -- auction.Auction as JSON
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (auction_id, seq)
);

CREATE TABLE auction_leases (
    auction_id     uuid PRIMARY KEY REFERENCES auctions (id) ON DELETE CASCADE,
    owner_instance text NOT NULL,
    owner_addr     text NOT NULL DEFAULT '',              -- used by Stage 2 forwarding
    epoch          bigint NOT NULL CONSTRAINT auction_leases_epoch_positive CHECK (epoch > 0),
    acquired_at    timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL
);
CREATE INDEX auction_leases_owner_idx ON auction_leases (owner_instance);

CREATE TABLE streamer_settings (
    streamer_id uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version     integer NOT NULL CONSTRAINT streamer_settings_version_positive CHECK (version > 0),
    settings    jsonb NOT NULL,                           -- dto.Settings without version
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE saves (
    id           uuid PRIMARY KEY,
    streamer_id  uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    kind         text NOT NULL CONSTRAINT saves_kind_check CHECK (kind IN ('named','autosave','safety')),
    name         text NOT NULL CONSTRAINT saves_name_len CHECK (char_length(name) BETWEEN 1 AND 100),
    auction_type text NOT NULL DEFAULT 'other',
    type_label   text NOT NULL DEFAULT '',
    lots         jsonb NOT NULL,                          -- []SavedLot (no bid records, no nicknames)
    lot_count    integer NOT NULL,
    total        bigint NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX saves_named_name_key ON saves (streamer_id, lower(name)) WHERE kind = 'named';
CREATE UNIQUE INDEX saves_slot_key ON saves (streamer_id, kind) WHERE kind <> 'named';
CREATE INDEX saves_streamer_idx ON saves (streamer_id, updated_at DESC);

-- ADR-0013: messages are deleted with their auction. Nullable: M3 inbox bids exist before one.
ALTER TABLE bid_texts ADD COLUMN auction_id uuid REFERENCES auctions (id) ON DELETE CASCADE;
CREATE INDEX bid_texts_auction_id_idx ON bid_texts (auction_id) WHERE auction_id IS NOT NULL;

-- +goose Down
DROP INDEX bid_texts_auction_id_idx;
ALTER TABLE bid_texts DROP COLUMN auction_id;
DROP TABLE saves;
DROP TABLE streamer_settings;
DROP TABLE auction_leases;
DROP TABLE auction_snapshots;
DROP TABLE auction_events;
DROP TABLE auctions;
