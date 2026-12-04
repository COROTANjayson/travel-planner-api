-- +goose Up
-- Keep the linked activity's category like activity_name keeps its title, so a
-- record still shows it after the link is cleared or the activity is deleted.
ALTER TABLE expenses ADD COLUMN activity_category TEXT NOT NULL DEFAULT '';
ALTER TABLE expense_loans ADD COLUMN activity_category TEXT NOT NULL DEFAULT '';
ALTER TABLE personal_expenses ADD COLUMN activity_category TEXT NOT NULL DEFAULT '';
UPDATE expenses e SET activity_category=i.category FROM itinerary_items i WHERE e.activity_id=i.id;
UPDATE expense_loans e SET activity_category=i.category FROM itinerary_items i WHERE e.activity_id=i.id;
UPDATE personal_expenses e SET activity_category=i.category FROM itinerary_items i WHERE e.activity_id=i.id;

-- Linking a record copies the activity's category; unlinking keeps the last one.
-- +goose StatementBegin
CREATE FUNCTION linked_activity_category() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.activity_id IS NOT NULL THEN
  NEW.activity_category := COALESCE((SELECT category FROM itinerary_items WHERE id=NEW.activity_id), NEW.activity_category);
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER expense_linked_activity_category BEFORE INSERT OR UPDATE OF activity_id ON expenses FOR EACH ROW EXECUTE FUNCTION linked_activity_category();
CREATE TRIGGER loan_linked_activity_category BEFORE INSERT OR UPDATE OF activity_id ON expense_loans FOR EACH ROW EXECUTE FUNCTION linked_activity_category();
CREATE TRIGGER personal_linked_activity_category BEFORE INSERT OR UPDATE OF activity_id ON personal_expenses FOR EACH ROW EXECUTE FUNCTION linked_activity_category();

-- A category change reaches every record linked to the activity.
-- +goose StatementBegin
CREATE FUNCTION activity_category_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE expenses SET activity_category=NEW.category WHERE activity_id=NEW.id;
 UPDATE expense_loans SET activity_category=NEW.category WHERE activity_id=NEW.id;
 UPDATE personal_expenses SET activity_category=NEW.category WHERE activity_id=NEW.id;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER activity_category_changed AFTER UPDATE OF category ON itinerary_items FOR EACH ROW EXECUTE FUNCTION activity_category_changed();

-- +goose Down
DROP TRIGGER activity_category_changed ON itinerary_items;
DROP FUNCTION activity_category_changed();
DROP TRIGGER personal_linked_activity_category ON personal_expenses;
DROP TRIGGER loan_linked_activity_category ON expense_loans;
DROP TRIGGER expense_linked_activity_category ON expenses;
DROP FUNCTION linked_activity_category();
ALTER TABLE personal_expenses DROP COLUMN activity_category;
ALTER TABLE expense_loans DROP COLUMN activity_category;
ALTER TABLE expenses DROP COLUMN activity_category;
