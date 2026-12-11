-- 070_bio_email_engine.down.sql
--
-- Drops the enrolment and send tables and the columns 070 added to broadcasts.
--
-- ⚠ THIS DESTROYS THE SEND LEDGER, which is the record of what was actually transmitted to
-- whose address. Rolling this back and then rolling forward again means every active flow
-- enrolment is gone: subscribers mid-sequence are not re-enrolled, and any that ARE
-- re-enrolled by a later capture start again at step 1 and receive the welcome mail twice.
--
-- So this is a development convenience, not a production rollback. If 070 has to come out
-- of production, pause the flows first (bio_email_flows.status = 'paused'), leave these
-- tables in place, and drop them only once nobody is mid-sequence.

BEGIN;

DROP TABLE IF EXISTS bio_email_sends;
DROP TABLE IF EXISTS bio_flow_enrollments;

ALTER TABLE bio_email_broadcasts
    DROP COLUMN IF EXISTS send_cursor,
    DROP COLUMN IF EXISTS started_at,
    DROP COLUMN IF EXISTS failed_count;

COMMIT;
