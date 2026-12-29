-- Run once as the database administrator in the hihired database.
-- No login password: local PostgreSQL peer authentication only.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'hihired-jobs') THEN
        CREATE ROLE "hihired-jobs" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT;
    END IF;
END $$;
GRANT CONNECT ON DATABASE hihired TO "hihired-jobs";
GRANT USAGE ON SCHEMA public TO "hihired-jobs";
GRANT SELECT ON job_companies TO "hihired-jobs";
GRANT UPDATE (last_synced_at, last_sync_status, last_sync_error, sync_failure_count, is_active, updated_at)
    ON job_companies TO "hihired-jobs";
GRANT SELECT, INSERT, UPDATE ON job_postings, job_sync_runs TO "hihired-jobs";
GRANT USAGE ON SEQUENCE job_postings_id_seq, job_sync_runs_id_seq TO "hihired-jobs";
