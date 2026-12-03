-- +goose Up
-- Text people type is limited in characters, not bytes, so non-Latin scripts get the same room.
ALTER TABLE trips DROP CONSTRAINT trips_name_check;
ALTER TABLE trips ADD CONSTRAINT trips_name_check CHECK (length(trim(name)) > 0 AND char_length(name) <= 200);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_title_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_title_check CHECK (length(trim(title)) > 0 AND char_length(title) <= 200);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_notes_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_notes_check CHECK (char_length(notes) <= 10000);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_category_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_category_check CHECK (char_length(btrim(category)) BETWEEN 1 AND 100);
ALTER TABLE expenses DROP CONSTRAINT expenses_description_check;
ALTER TABLE expenses ADD CONSTRAINT expenses_description_check CHECK (length(trim(description)) > 0 AND char_length(description) <= 200);
ALTER TABLE personal_expenses DROP CONSTRAINT personal_expenses_description_check;
ALTER TABLE personal_expenses ADD CONSTRAINT personal_expenses_description_check CHECK (length(trim(description)) > 0 AND char_length(description) <= 200);
ALTER TABLE prep_tasks DROP CONSTRAINT prep_tasks_title_check;
ALTER TABLE prep_tasks ADD CONSTRAINT prep_tasks_title_check CHECK (length(trim(title)) > 0 AND char_length(title) <= 200);

-- +goose Down
-- Fails if text saved under the character limits is now over the byte limits; shorten it first.
ALTER TABLE trips DROP CONSTRAINT trips_name_check;
ALTER TABLE trips ADD CONSTRAINT trips_name_check CHECK (length(trim(name)) > 0 AND octet_length(name) <= 200);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_title_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_title_check CHECK (length(trim(title)) > 0 AND octet_length(title) <= 200);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_notes_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_notes_check CHECK (octet_length(notes) <= 10000);
ALTER TABLE itinerary_items DROP CONSTRAINT itinerary_items_category_check;
ALTER TABLE itinerary_items ADD CONSTRAINT itinerary_items_category_check CHECK (octet_length(btrim(category)) BETWEEN 1 AND 100);
ALTER TABLE expenses DROP CONSTRAINT expenses_description_check;
ALTER TABLE expenses ADD CONSTRAINT expenses_description_check CHECK (length(trim(description)) > 0 AND octet_length(description) <= 200);
ALTER TABLE personal_expenses DROP CONSTRAINT personal_expenses_description_check;
ALTER TABLE personal_expenses ADD CONSTRAINT personal_expenses_description_check CHECK (length(trim(description)) > 0 AND octet_length(description) <= 200);
ALTER TABLE prep_tasks DROP CONSTRAINT prep_tasks_title_check;
ALTER TABLE prep_tasks ADD CONSTRAINT prep_tasks_title_check CHECK (length(trim(title)) > 0 AND octet_length(title) <= 200);
