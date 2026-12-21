ALTER TABLE users
  ADD COLUMN role        VARCHAR(16) NOT NULL DEFAULT 'user' AFTER plan,
  ADD COLUMN disabled_at DATETIME    NULL;
ALTER TABLE links
  ADD COLUMN disabled_at DATETIME NULL;
ALTER TABLE audit_log
  ADD KEY idx_created (created_at);
