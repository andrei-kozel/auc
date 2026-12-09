-- PD-25 (m4-design §11): every preset now includes View amounts (bit 9, auction.PermViewAmounts
-- = 512), since the board is on stream anyway. Grants and invites store the preset next to its
-- bits, so rows on the Helper or Moderator preset get the bit and stay on their preset; custom
-- sets are left as the streamer made them.

-- +goose Up
UPDATE moderator_grants  SET permissions = permissions | 512 WHERE preset IN ('helper', 'moderator');
UPDATE moderator_invites SET permissions = permissions | 512 WHERE preset IN ('helper', 'moderator');

-- +goose Down
UPDATE moderator_grants  SET permissions = permissions & ~512 WHERE preset IN ('helper', 'moderator');
UPDATE moderator_invites SET permissions = permissions & ~512 WHERE preset IN ('helper', 'moderator');
