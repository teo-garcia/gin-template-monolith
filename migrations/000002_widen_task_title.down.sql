-- Development only. Fails if a title longer than 200 characters exists.
ALTER TABLE tasks ALTER COLUMN title TYPE VARCHAR(200);
