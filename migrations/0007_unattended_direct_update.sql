ALTER TABLE unattended_mode ADD COLUMN direct_update INTEGER NOT NULL DEFAULT 0 CHECK (direct_update IN (0, 1));
