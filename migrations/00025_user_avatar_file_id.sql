-- +goose Up
-- ImageKit's file ID, so a replaced or removed photo can be deleted from storage.
ALTER TABLE users ADD COLUMN avatar_file_id TEXT CHECK (char_length(avatar_file_id) <= 100);

-- +goose Down
-- Photos uploaded before rollback can then only be removed from ImageKit by hand.
ALTER TABLE users DROP COLUMN avatar_file_id;
