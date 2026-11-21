-- M2 Wheel: wheel endings in auctions, and each streamer's own wheel list
-- (docs/architecture/m2-design.md §3).

-- +goose Up
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none','wheel'));
ALTER TABLE auctions
    ADD COLUMN winner_effective   bigint,
    ADD COLUMN winner_pool        bigint,   -- Winner.PoolTotal; NULL for auctions ended before M2
    ADD COLUMN winner_at_or_below bigint,
    ADD COLUMN winner_spin_seq    bigint;

-- One own wheel list per streamer (m2-design §5). Names may be viewer nicknames: the list
-- expires 30 days after its last change (expires_at) and is deleted then.
CREATE TABLE wheel_lists (
    streamer_id    uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version        integer NOT NULL CONSTRAINT wheel_lists_version_positive CHECK (version > 0),
    items          jsonb NOT NULL,                     -- []auction.WheelItem
    item_count     integer NOT NULL CONSTRAINT wheel_lists_item_count CHECK (item_count BETWEEN 0 AND 2000),
    last_spin      jsonb,                              -- {spin: auction.Spin, listVersion, clientSpinId}
    updated_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL
);
CREATE INDEX wheel_lists_expires_at_idx ON wheel_lists (expires_at);

-- +goose Down
-- Fails while auctions ended by the wheel exist (by design: it would lose their method).
DROP TABLE wheel_lists;
ALTER TABLE auctions DROP COLUMN winner_spin_seq, DROP COLUMN winner_at_or_below,
    DROP COLUMN winner_pool, DROP COLUMN winner_effective;
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none'));
