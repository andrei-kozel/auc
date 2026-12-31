-- M7 wheel games and verifiable random (docs/architecture/m7-wheels-design.md §4, §6).

-- +goose Up
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check
    CHECK (end_method IN ('topBid', 'none', 'wheel', 'dropout', 'battle')) NOT VALID;
ALTER TABLE auctions VALIDATE CONSTRAINT auctions_end_method_check;

-- One row per seal of a verifiable wheel. No column holds a lot name.
CREATE TABLE wheel_tickets (
    id          uuid PRIMARY KEY,
    streamer_id uuid NOT NULL,
    auction_id  uuid NOT NULL,
    n           integer NOT NULL CONSTRAINT wheel_tickets_n_positive CHECK (n > 0),
    hash        text NOT NULL,
    seed        text,                 -- once the result is drawn; shown from open_at on
    draw        jsonb,                -- auction.TicketDraw: what the seal was used for
    cancelled   boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    open_at     timestamptz,          -- when the wheel stops
    CONSTRAINT wheel_tickets_open CHECK ((seed IS NULL) = (open_at IS NULL)),
    CONSTRAINT wheel_tickets_auction_n UNIQUE (auction_id, n),
    FOREIGN KEY (streamer_id, auction_id) REFERENCES auctions (streamer_id, id) ON DELETE CASCADE
);

-- +goose Down
-- Fails while auctions ended by a game exist (by design: it would lose their method).
DROP TABLE wheel_tickets;
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none','wheel'));
