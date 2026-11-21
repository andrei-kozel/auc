-- Validates the constraints 00006 added NOT VALID, for the rows that existed before. VALIDATE
-- takes SHARE UPDATE EXCLUSIVE on the table (and ROW SHARE on the referenced one): reads and
-- writes go on while it scans. One statement per transaction, so no lock is held longer
-- than its own scan.

-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE bid_texts VALIDATE CONSTRAINT bid_texts_auction_same_streamer_fkey;
ALTER TABLE auctions VALIDATE CONSTRAINT auctions_live_no_result;
ALTER TABLE auctions VALIDATE CONSTRAINT auctions_winner_lot;
ALTER TABLE saves VALIDATE CONSTRAINT saves_counts_nonnegative;

-- +goose Down
-- Validation cannot be undone (and need not be): 00006's down removes the constraints.
SELECT 1;
