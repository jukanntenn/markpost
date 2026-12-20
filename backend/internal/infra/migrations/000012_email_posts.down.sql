DROP TABLE post_emails;
ALTER TABLE posts DROP CONSTRAINT posts_kind_check, DROP COLUMN kind;
