-- 070_bio_email_engine.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- The two tables the email engine cannot run without.
--
-- WHY THIS IS A NEW MIGRATION AND NOT AN EDIT TO 066. 066 is applied in production and
-- the runner checksums applied files, so changing it is fatal on the next boot. That
-- era is over; everything from here is additive.
--
-- ── WHAT 066 LEFT OUT ────────────────────────────────────────────────────────
-- bio_email_flows stores a flow's STEPS as JSONB, which describes what to send. Nothing
-- records WHO IS WHERE: which subscriber has received step 1 and is waiting for step 2,
-- and when that step falls due. Without that a multi-step sequence is undeliverable --
-- the engine has no way to distinguish somebody who joined an hour ago from somebody
-- who finished the sequence last month.
--
-- ── AND WHY A SEND LEDGER IS NOT OPTIONAL ────────────────────────────────────
-- Sending is not idempotent and cannot be made so after the fact: a worker that crashes
-- between "the provider accepted this" and "we wrote that down" has already delivered
-- the mail. On the next run it would send again.
--
-- Double-sending marketing email is not a cosmetic bug. It is the single fastest way to
-- get a sending domain blocked, and the damage lands on every customer on the platform,
-- not just the one whose flow misfired.
--
-- So a send is CLAIMED before it is attempted: the ledger row is inserted first, and its
-- unique index is what makes the claim exclusive. The deliberate consequence is that a
-- crash mid-send leaves a row marked 'claimed' rather than 'sent' and that mail is never
-- retried. Under-sending one email is recoverable. Double-sending is not.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── Enrolments: who is where in which flow ─────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_flow_enrollments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    flow_id         UUID NOT NULL REFERENCES bio_email_flows(id) ON DELETE CASCADE,
    customer_id     UUID NOT NULL REFERENCES bio_customers(id) ON DELETE CASCADE,

    -- The NEXT step to send, zero-based. Equal to the step count means finished.
    step_index      INTEGER NOT NULL DEFAULT 0,

    -- When that step falls due. The worker's only selection criterion.
    next_run_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    status          TEXT NOT NULL DEFAULT 'active'
                    CHECK (status IN ('active', 'completed', 'cancelled', 'failed')),

    -- Why an enrolment stopped, for the one question support actually gets asked:
    -- "why did my customer not get the email".
    stopped_reason  TEXT,

    enrolled_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- ONE ENROLMENT PER PERSON PER FLOW.
    --
    -- The anti-duplicate guard, at the level where it cannot be raced. A subscriber who
    -- fills the same form twice, or is captured by two blocks on one page, must not
    -- receive the welcome sequence twice -- and an application-level check cannot promise
    -- that, because two concurrent captures both pass it.
    CONSTRAINT ux_bio_flow_enroll_once UNIQUE (flow_id, customer_id)
);

-- The worker's query: active enrolments that are due. Partial, because a completed
-- enrolment is never selected again and there will eventually be far more of those than
-- active ones.
CREATE INDEX IF NOT EXISTS idx_bio_flow_enroll_due
    ON bio_flow_enrollments (next_run_at)
    WHERE status = 'active';

CREATE INDEX IF NOT EXISTS idx_bio_flow_enroll_workspace
    ON bio_flow_enrollments (workspace_id, flow_id);

-- ─── Send ledger ────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_email_sends (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,

    -- Exactly one of these is set. A flow send names its enrolment and step; a broadcast
    -- send names the broadcast and the recipient.
    enrollment_id   UUID REFERENCES bio_flow_enrollments(id) ON DELETE CASCADE,
    step_index      INTEGER,
    broadcast_id    UUID REFERENCES bio_email_broadcasts(id) ON DELETE CASCADE,

    customer_id     UUID NOT NULL REFERENCES bio_customers(id) ON DELETE CASCADE,

    -- Recorded as sent, not looked up later. The address may change or be erased under a
    -- GDPR request, and an audit of what we actually transmitted must survive that.
    to_email        TEXT NOT NULL,
    subject         TEXT NOT NULL,

    status          TEXT NOT NULL DEFAULT 'claimed'
                    CHECK (status IN ('claimed', 'sent', 'failed', 'skipped')),
    -- 'claimed' with no sent_at after a crash means the outcome is UNKNOWN: the provider
    -- may or may not have delivered it. Such a row is never retried, by design.
    provider_message_id TEXT,
    error           TEXT,

    claimed_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at         TIMESTAMPTZ,

    CONSTRAINT ck_bio_sends_one_source CHECK (
        (enrollment_id IS NOT NULL AND broadcast_id IS NULL) OR
        (enrollment_id IS NULL AND broadcast_id IS NOT NULL)
    )
);

-- ── The idempotency keys ────────────────────────────────────────────────────
--
-- These two indexes ARE the exactly-once guarantee. The engine inserts a row and treats a
-- unique violation as "already claimed, skip" -- so the database decides who sends, and two
-- workers racing on the same step cannot both win.
--
-- Partial rather than one composite index with NULLS NOT DISTINCT, which needs Postgres 15.
CREATE UNIQUE INDEX IF NOT EXISTS ux_bio_sends_flow_step
    ON bio_email_sends (enrollment_id, step_index)
    WHERE enrollment_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS ux_bio_sends_broadcast_recipient
    ON bio_email_sends (broadcast_id, customer_id)
    WHERE broadcast_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_bio_sends_workspace_time
    ON bio_email_sends (workspace_id, claimed_at DESC);

-- ─── Broadcast progress ─────────────────────────────────────────────────────
-- A broadcast to twenty thousand people cannot be one transaction, so it is sent in
-- batches across worker runs and has to remember where it stopped. Without this a restart
-- mid-broadcast either starts over -- which the ledger would then correctly refuse, leaving
-- the broadcast permanently stuck -- or is abandoned silently.
ALTER TABLE bio_email_broadcasts
    ADD COLUMN IF NOT EXISTS send_cursor TEXT,
    ADD COLUMN IF NOT EXISTS started_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS failed_count INTEGER NOT NULL DEFAULT 0;

COMMIT;
