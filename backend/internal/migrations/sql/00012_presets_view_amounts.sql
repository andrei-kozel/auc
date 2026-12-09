-- PD-25 (m4-design §11): every preset now includes View amounts (bit 9, auction.PermViewAmounts
-- = 512), since the board is on stream anyway. Grants and invites can store explicit permissions
-- alongside a preset label, so match the exact old Helper (2051) and Moderator (3183) bitsets
-- before adding 512; customized sets are left as the streamer made them.

-- +goose Up
UPDATE moderator_grants
   SET permissions = permissions | 512
 WHERE (preset = 'helper' AND permissions = 2051)
    OR (preset = 'moderator' AND permissions = 3183);

UPDATE moderator_invites
   SET permissions = permissions | 512
 WHERE (preset = 'helper' AND permissions = 2051)
    OR (preset = 'moderator' AND permissions = 3183);

-- +goose Down
UPDATE moderator_grants
   SET permissions = permissions & ~512
 WHERE (preset = 'helper' AND permissions = 2563)
    OR (preset = 'moderator' AND permissions = 3695);

UPDATE moderator_invites
   SET permissions = permissions & ~512
 WHERE (preset = 'helper' AND permissions = 2563)
    OR (preset = 'moderator' AND permissions = 3695);
