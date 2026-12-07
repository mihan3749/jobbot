-- A NULL vacancy marks a Telegram post checked and classified as non-vacancy.
ALTER TABLE vacancy_identities ALTER COLUMN vacancy_id DROP NOT NULL;
