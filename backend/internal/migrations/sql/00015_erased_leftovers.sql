-- Rows written before two fixes of the M5 QA (2026-12-31). A later redemption of an erased viewer
-- kept its message and raw payload (with the name); ingest no longer stores them (PD5-16). And
-- auctions.bid_count counted the parts of a split bid one by one; like the dashboard it counts
-- the original bid once (PD5-11). An auction not projected yet keeps its count.

-- +goose Up
DELETE FROM bid_texts t USING participants p WHERE p.id = t.participant_id AND p.erased_at IS NOT NULL;
UPDATE inbox i SET raw = NULL FROM participants p
 WHERE p.id = i.participant_id AND p.erased_at IS NOT NULL AND i.raw IS NOT NULL;
UPDATE auctions a SET bid_count = (SELECT count(DISTINCT b.text_key) FROM history_bids b WHERE b.auction_id = a.id)
 WHERE a.status = 'ended' AND a.history_version IS NOT NULL;

-- +goose Down
SELECT 1; -- the deleted data is gone, and the old counts were wrong
