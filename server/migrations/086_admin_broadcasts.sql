-- 086. Operator messages to every user
--
-- The operator console's Messages page writes one message to all users: as a
-- website notification (inserted for everyone when it is sent), by email, or
-- both. Emails go out in the background, one per person, so this row records
-- the message and how far the sending has got:
--
--   * email_cursor is the last user id handled. Users are walked in id order
--     and the cursor moves BEFORE each send, so a restart or a deploy mid-run
--     resumes where it stopped and never mails anyone twice;
--   * lease_until stops two workers sending the same broadcast at once;
--   * the partial unique index allows only one broadcast to be sending at a time.
--
-- created_at also fixes the audience: people who sign up while it is sending do
-- not get it.

CREATE TABLE IF NOT EXISTS admin_broadcasts (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    created_by            UUID        REFERENCES users(id) ON DELETE SET NULL,
    created_by_email      TEXT        NOT NULL DEFAULT '',
    subject               TEXT        NOT NULL CHECK (char_length(subject) BETWEEN 1 AND 120),
    message               TEXT        NOT NULL CHECK (char_length(message) BETWEEN 1 AND 5000),
    send_email            BOOLEAN     NOT NULL DEFAULT FALSE,
    send_notification     BOOLEAN     NOT NULL DEFAULT FALSE,
    status                TEXT        NOT NULL DEFAULT 'sending'
                                      CHECK (status IN ('sending', 'done', 'stopped')),
    email_recipients      INTEGER     NOT NULL DEFAULT 0,
    emails_sent           INTEGER     NOT NULL DEFAULT 0,
    emails_failed         INTEGER     NOT NULL DEFAULT 0,
    notifications_created INTEGER     NOT NULL DEFAULT 0,
    email_cursor          UUID,
    lease_until           TIMESTAMPTZ,
    last_error            TEXT        NOT NULL DEFAULT '',
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at           TIMESTAMPTZ,
    CHECK (send_email OR send_notification)
);

CREATE INDEX IF NOT EXISTS idx_admin_broadcasts_created
    ON admin_broadcasts (created_at DESC);

CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_broadcasts_one_sending
    ON admin_broadcasts ((true)) WHERE status = 'sending';
