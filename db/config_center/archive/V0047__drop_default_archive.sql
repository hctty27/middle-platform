-- 目标库：config_center。仅在全站升级完成且不再需要回滚至旧版（e7a860d2caf2）后执行。
-- 废除 sdk_event_definition.default_archive 及其 CHECK 约束（历史增量 V0032/V0034/V0039/V0040/V0042 保留不变）。

SET @chk_name := (
  SELECT tc.CONSTRAINT_NAME
  FROM information_schema.TABLE_CONSTRAINTS tc
  JOIN information_schema.CHECK_CONSTRAINTS cc
    ON tc.CONSTRAINT_SCHEMA = cc.CONSTRAINT_SCHEMA
   AND tc.CONSTRAINT_NAME = cc.CONSTRAINT_NAME
  WHERE tc.TABLE_SCHEMA = DATABASE()
    AND tc.TABLE_NAME = 'sdk_event_definition'
    AND tc.CONSTRAINT_TYPE = 'CHECK'
    AND cc.CHECK_CLAUSE LIKE '%default_archive%'
  LIMIT 1
);

SET @has_col := (
  SELECT COUNT(*)
  FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA = DATABASE()
    AND TABLE_NAME = 'sdk_event_definition'
    AND COLUMN_NAME = 'default_archive'
);

SET @ddl := CASE
  WHEN @has_col > 0 AND @chk_name IS NOT NULL THEN
    CONCAT('ALTER TABLE sdk_event_definition DROP CHECK `', @chk_name, '`, DROP COLUMN default_archive')
  WHEN @has_col > 0 THEN
    'ALTER TABLE sdk_event_definition DROP COLUMN default_archive'
  ELSE
    'SELECT 1'
END;

PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
