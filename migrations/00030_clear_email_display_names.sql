-- +goose Up
-- Sign-in used to save Auth0's name claim even when it was just the email, which then
-- showed on shared templates. Clear those; names people chose themselves stay.
UPDATE users SET display_name='', updated_at=now()
WHERE NOT name_customized AND lower(display_name)=lower(email);

-- +goose Down
-- Nothing to restore: sign-in no longer saves an email as a name.
SELECT 1;
