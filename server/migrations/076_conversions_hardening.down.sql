-- Rollback of 076.
--
-- Drops the refund columns and indexes. The section-2 data correction (legacy
-- Stripe refunds flipped from +amount sales to -amount refunds, counters fixed)
-- is intentionally NOT reverted: the corrected amounts are the true figures and
-- restoring them would re-inflate revenue. Refund rows stay as negative-amount
-- sale_events, which pre-076 readers sum correctly.
DROP INDEX IF EXISTS idx_sale_events_customer_currency;
DROP INDEX IF EXISTS idx_sale_events_refund_of;

ALTER TABLE sale_events
    DROP COLUMN IF EXISTS refund_of,
    DROP COLUMN IF EXISTS is_refund;
