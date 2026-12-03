-- 目标数据库：config_center。先备份 sdk_channel_app，再执行。
-- 将旧版共享 features 对象完整复制到 test/prod 两个环境，保持升级前两个环境的行为一致。
-- 本迁移必须且只能执行一次；不要重复执行，否则会再次嵌套 features。
-- 本脚本只迁移 JSON 数据，不新增表或列。

-- 预览将迁移的渠道包数量。
SELECT COUNT(*) AS rows_to_migrate
FROM sdk_channel_app
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features')) = 'OBJECT';

START TRANSACTION;

UPDATE sdk_channel_app
SET
    config = JSON_SET(
        config,
        '$.features',
        JSON_OBJECT(
            'test', JSON_EXTRACT(config, '$.features'),
            'prod', JSON_EXTRACT(config, '$.features')
        )
    ),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features')) = 'OBJECT';

COMMIT;

-- 验证：以下查询应返回 0，表示所有 features 对象均已拆分为两个环境对象。
SELECT COUNT(*) AS features_missing_environment
FROM sdk_channel_app
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features')) = 'OBJECT'
  AND (
      COALESCE(JSON_TYPE(JSON_EXTRACT(config, '$.features.test')), '') <> 'OBJECT'
      OR COALESCE(JSON_TYPE(JSON_EXTRACT(config, '$.features.prod')), '') <> 'OBJECT'
  );

-- 抽查迁移结果；同一份旧配置应同时出现在 test 和 prod。
SELECT code, JSON_PRETTY(JSON_EXTRACT(config, '$.features')) AS features
FROM sdk_channel_app
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features.test')) = 'OBJECT'
   OR JSON_TYPE(JSON_EXTRACT(config, '$.features.prod')) = 'OBJECT'
ORDER BY id;
