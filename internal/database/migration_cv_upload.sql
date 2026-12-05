-- 1. Add CV bytea field to developer_profile
ALTER TABLE public.developer_profile ADD COLUMN cv BYTEA DEFAULT NULL;

-- 2. Create cv_download_tracking table
CREATE TABLE public.cv_download_tracking (
    id CHAR(27) NOT NULL PRIMARY KEY,
    developer_profile_id CHAR(27) NOT NULL REFERENCES public.developer_profile(id),
    user_id CHAR(27) NOT NULL, -- references users(id) potentially
    downloaded_at TIMESTAMP NOT NULL DEFAULT NOW()
);
