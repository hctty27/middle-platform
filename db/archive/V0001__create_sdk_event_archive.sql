-- Run only in the separate research database. Never in config_center.
CREATE TABLE IF NOT EXISTS sdk_event_archive (
 id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '归档记录ID',
 channel_app_id BIGINT NOT NULL,
 event_type VARCHAR(128) NOT NULL,
 env VARCHAR(8) NOT NULL,
 data JSON NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY (id),
 KEY idx_app_env_time (channel_app_id, env, created_at),
 KEY idx_app_event_time (channel_app_id, env, event_type, created_at),
 CONSTRAINT chk_archive_env CHECK (env IN ('test','prod'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
