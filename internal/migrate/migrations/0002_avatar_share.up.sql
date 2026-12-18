ALTER TABLE avatars
    ADD COLUMN IF NOT EXISTS share_token TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_avatars_share_token
    ON avatars(share_token)
    WHERE share_token <> '';
