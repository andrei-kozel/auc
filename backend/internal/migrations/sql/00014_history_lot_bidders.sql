-- M5 PR 7 (m5-design §3.4, As built M5 PR 7): the popular-lots query missed its 200 ms budget
-- on the EXPLAIN fixture (500 auctions, 500,000 bids) when it counted distinct bidders from
-- history_bids, so the projection stores each lot's distinct non-staff bidder ids. Ids only,
-- like every read model (V4). Rows projected before this column exist only in development.

-- +goose Up
ALTER TABLE history_lots ADD COLUMN bidder_ids uuid[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE history_lots DROP COLUMN bidder_ids;
