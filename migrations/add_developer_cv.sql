-- Migration for Algora bounty issue #74: developer CV upload.
-- The repo has no migration runner; latest-schema.sql already contains
-- this final state for fresh installs. Apply this file once to an
-- existing database:
--   psql "$DATABASE_URL" -f migrations/add_developer_cv.sql

-- CV file stored on the developer profile (PDF bytes).
ALTER TABLE public.developer_profile ADD COLUMN IF NOT EXISTS cv bytea;

-- LinkedIn URL is optional on sign up / profile update.
ALTER TABLE public.developer_profile ALTER COLUMN linkedin_url DROP NOT NULL;

-- Audit trail: one row per CV download, snapshotting the downloaded CV.
CREATE TABLE IF NOT EXISTS public.developer_cv_download (
    id character(27) NOT NULL PRIMARY KEY,
    developer_profile_id character(27) NOT NULL,
    cv bytea,
    user_id character(27) NOT NULL,
    downloaded_at timestamp without time zone NOT NULL
);

CREATE INDEX IF NOT EXISTS developer_cv_download_profile_id_idx
    ON public.developer_cv_download (developer_profile_id);
