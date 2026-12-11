-- migrations/015_domain_verification_token.sql
-- Add verification_token column to domains table for DNS verification

ALTER TABLE domains ADD COLUMN IF NOT EXISTS verification_token TEXT;
CREATE INDEX IF NOT EXISTS idx_domains_verification_token ON domains(verification_token) WHERE verification_token IS NOT NULL;
