-- 076: conversions hardening — first-class refunds + per-currency read support.
--
-- Additive except for one data correction (section 2), explained below.

-- ─── 1. Refund rows on sale_events ──────────────────────────────────────────
--
-- A refund is a sale_events row with is_refund = TRUE and a NEGATIVE amount /
-- amount_minor, so SUM(amount) nets it out. refund_of is the reference being
-- refunded (Stripe charge id, order id, invoice id); the Stripe webhook reports a
-- cumulative amount_refunded per charge and only the delta not yet recorded for
-- that refund_of is written. No CHECK constraint on sale_events.amount exists
-- (030/058), so negatives need no constraint change.
ALTER TABLE sale_events
    ADD COLUMN IF NOT EXISTS is_refund BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS refund_of TEXT;

CREATE INDEX IF NOT EXISTS idx_sale_events_refund_of
    ON sale_events (workspace_id, refund_of) WHERE is_refund;

-- Per-currency revenue per customer (customers list / detail / export).
CREATE INDEX IF NOT EXISTS idx_sale_events_customer_currency
    ON sale_events (customer_id, currency);

-- ─── 2. Correct refunds previously recorded as positive sales ───────────────
--
-- The old Stripe charge.refunded handler passed the POSITIVE amount_refunded into
-- RecordSale, so every refund was stored as an ordinary sale: +amount revenue and
-- +1 sales on both the customer and the link. Those rows are identifiable by the
-- idempotency key the handler gave them ('stripe_refund_<charge id>') plus
-- event_name 'Refund'. Flip them to negative refund rows and correct the counters
-- by -2 x amount (remove the wrong +amount, apply the real -amount) and -1 sale.
-- Counters are clamped at 0.
WITH flipped AS (
    UPDATE sale_events
       SET is_refund    = TRUE,
           amount       = -amount,
           amount_minor = -COALESCE(amount_minor, amount),
           refund_of    = substring(event_id FROM 15)
     WHERE is_refund = FALSE
       AND event_name = 'Refund'
       AND amount > 0
       AND event_id LIKE 'stripe\_refund\_%'
    RETURNING customer_id, link_id, -amount AS refunded
), per_customer AS (
    UPDATE customers c
       SET sale_amount = GREATEST(c.sale_amount - 2 * f.total, 0),
           sales       = GREATEST(c.sales - f.n, 0),
           updated_at  = NOW()
      FROM (SELECT customer_id, SUM(refunded) AS total, COUNT(*) AS n
              FROM flipped GROUP BY customer_id) f
     WHERE c.id = f.customer_id
    RETURNING c.id
)
UPDATE links l
   SET sale_amount = GREATEST(l.sale_amount - 2 * f.total, 0),
       sales       = GREATEST(l.sales - f.n, 0)
  FROM (SELECT link_id, SUM(refunded) AS total, COUNT(*) AS n
          FROM flipped WHERE link_id IS NOT NULL GROUP BY link_id) f
 WHERE l.id = f.link_id;
