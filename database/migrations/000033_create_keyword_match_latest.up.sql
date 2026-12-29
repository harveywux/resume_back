-- Even a successful run with zero results must supersede the previous resume.
CREATE TABLE IF NOT EXISTS keyword_match_latest (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    resume_hash TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
