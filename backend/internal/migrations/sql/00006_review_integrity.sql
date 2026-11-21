-- Integrity constraints from the M1 code review (L9, L10), added without long locks: the
-- foreign key and the checks are added NOT VALID (enforced for new rows at once; only
-- catalog changes under a brief lock), and 00008 validates them for existing rows under a
-- lock that blocks neither reads nor writes. The unique index on auctions (one row per
-- auction, a small table) is built plainly: CREATE INDEX CONCURRENTLY would wait for the
-- other instances queued on the migration advisory lock. One transaction, so a failure
-- leaves nothing half done.

-- +goose Up
-- A bid message belongs to an auction of the same streamer (as it does to a participant of
-- the same streamer, 00004). Replaces the single-column key of 00003 (the new key is added
-- first, so deletes cascade throughout); auction_id stays nullable (M3 inbox bids exist
-- before an auction), and a NULL skips the check.
CREATE UNIQUE INDEX auctions_streamer_id_id_key ON auctions (streamer_id, id);
ALTER TABLE auctions ADD CONSTRAINT auctions_streamer_id_id_key UNIQUE USING INDEX auctions_streamer_id_id_key;
ALTER TABLE bid_texts
    ADD CONSTRAINT bid_texts_auction_same_streamer_fkey
    FOREIGN KEY (streamer_id, auction_id) REFERENCES auctions (streamer_id, id) ON DELETE CASCADE NOT VALID;
ALTER TABLE bid_texts DROP CONSTRAINT bid_texts_auction_id_fkey;

-- A live auction has no result yet; an ended one names its winning lot exactly when it has
-- a winner (topBid, wheel) and none for 'none'.
ALTER TABLE auctions ADD CONSTRAINT auctions_live_no_result CHECK (
    status = 'ended' OR num_nonnulls(ended_at, end_method, final_seq, winner_lot_id, winner_name,
        winner_total, lot_count, bid_count, total, winner_effective, winner_pool,
        winner_at_or_below, winner_spin_seq) = 0) NOT VALID;
ALTER TABLE auctions ADD CONSTRAINT auctions_winner_lot CHECK (
    end_method IS NULL OR (end_method = 'none') = (winner_lot_id IS NULL)) NOT VALID;

ALTER TABLE saves ADD CONSTRAINT saves_counts_nonnegative CHECK (lot_count >= 0 AND total >= 0) NOT VALID;

-- +goose Down
ALTER TABLE saves DROP CONSTRAINT saves_counts_nonnegative;
ALTER TABLE auctions DROP CONSTRAINT auctions_winner_lot;
ALTER TABLE auctions DROP CONSTRAINT auctions_live_no_result;
ALTER TABLE bid_texts
    ADD CONSTRAINT bid_texts_auction_id_fkey FOREIGN KEY (auction_id) REFERENCES auctions (id) ON DELETE CASCADE;
ALTER TABLE bid_texts DROP CONSTRAINT bid_texts_auction_same_streamer_fkey;
ALTER TABLE auctions DROP CONSTRAINT auctions_streamer_id_id_key;
