-- An empty fingerprint marks a cache entry without a verified upstream source.
ALTER TABLE assets ADD COLUMN IF NOT EXISTS upstream_source_url_hash TEXT NOT NULL DEFAULT '';
