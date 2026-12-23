-- +goose Up
-- The cover drawing the author chose; null means the app suggests one.
ALTER TABLE trip_templates ADD COLUMN cover TEXT
  CHECK (cover IN ('temple','coast','market','terraces','peaks','river','pines','city','desert','snow','countryside','hills'));

-- +goose Down
-- Templates go back to suggested covers.
ALTER TABLE trip_templates DROP COLUMN cover;
