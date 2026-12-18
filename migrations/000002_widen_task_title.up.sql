-- Titles may be up to 255 characters, matching the other backend templates.
ALTER TABLE tasks ALTER COLUMN title TYPE VARCHAR(255);
