-- Drain old publishers and GC before switching replicas. Older publishers do
-- not renew leases. A NULL lease preserves eligibility for pre-upgrade intents.
ALTER TABLE pending_blob_deletes
    ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;
