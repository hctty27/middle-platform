ALTER TABLE sdk_event_definition
 ADD COLUMN default_archive TINYINT NOT NULL DEFAULT 0 COMMENT '新建渠道包时是否默认保存' AFTER enabled,
 ADD CHECK (default_archive IN (0,1));

UPDATE sdk_event_definition SET default_archive=1
WHERE event_scope='game' AND event_code IN ('role_create','role_login','role_offline');
