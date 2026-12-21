-- Email posts (MRFC 2026-12-20-email-posts): posts.kind tells a markdown post
-- from an email post. The default keeps every existing row, and every insert
-- that omits the column, a markdown post. post_emails holds what only an email
-- post has — the original RFC 5322 message and the header fields its page and
-- Feishu card show — in a 1:1 row, so the list and render paths never drag the
-- message along.
ALTER TABLE posts
    ADD COLUMN kind varchar(32) NOT NULL DEFAULT 'markdown',
    ADD CONSTRAINT posts_kind_check CHECK (kind IN ('markdown', 'email'));

CREATE TABLE post_emails (
    post_id bigint NOT NULL PRIMARY KEY,
    user_id bigint NOT NULL,
    message_id text NOT NULL DEFAULT '',
    raw_mime bytea NOT NULL,
    subject text NOT NULL DEFAULT '',
    from_name text NOT NULL DEFAULT '',
    from_address text NOT NULL DEFAULT '',
    to_addrs text NOT NULL DEFAULT '',
    cc_addrs text NOT NULL DEFAULT '',
    sent_at timestamp with time zone,
    notify_type varchar(16) NOT NULL DEFAULT 'info',
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    CONSTRAINT fk_post_emails_post FOREIGN KEY (post_id) REFERENCES posts (id) ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT fk_post_emails_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT post_emails_notify_type_check CHECK (notify_type IN ('info', 'success', 'warning', 'failure'))
);

-- One message is one post per user. An SMTP sender retries after any non-2xx
-- (mailrise answers 450), so a re-delivery must find the first post instead of
-- creating a second. A message without a Message-ID cannot be recognised and
-- is exempt from the index.
CREATE UNIQUE INDEX post_emails_user_message_uidx
    ON post_emails (user_id, message_id)
    WHERE message_id <> '';

-- The message is read only on its own page; compress it like post bodies.
ALTER TABLE post_emails ALTER COLUMN raw_mime SET COMPRESSION lz4;
