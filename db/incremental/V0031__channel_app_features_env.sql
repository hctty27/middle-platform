-- 目标数据库：config_center。先备份 sdk_channel_app，再执行。
-- 将旧版共享 features 对象复制到 test/prod 两个环境，保持升级前两个环境的行为一致。
-- 已经是新结构（test/prod 均为对象）的记录保持不变；其他渠道包字段不受影响。
-- 本脚本只迁移 JSON 数据，不新增表或列。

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
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features')) = 'OBJECT'
  AND NOT (
      JSON_TYPE(JSON_EXTRACT(config, '$.features.test')) = 'OBJECT'
      AND JSON_TYPE(JSON_EXTRACT(config, '$.features.prod')) = 'OBJECT'
  );

COMMIT;

-- 验证：以下查询应返回 0，表示没有遗留的共享 features 对象。
SELECT COUNT(*) AS legacy_shared_features
FROM sdk_channel_app
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features')) = 'OBJECT'
  AND NOT (
      JSON_TYPE(JSON_EXTRACT(config, '$.features.test')) = 'OBJECT'
      AND JSON_TYPE(JSON_EXTRACT(config, '$.features.prod')) = 'OBJECT'
  );

-- 抽查迁移结果；同一份旧配置应同时出现在 test 和 prod。
SELECT code, JSON_PRETTY(JSON_EXTRACT(config, '$.features')) AS features
FROM sdk_channel_app
WHERE JSON_TYPE(JSON_EXTRACT(config, '$.features.test')) = 'OBJECT'
   OR JSON_TYPE(JSON_EXTRACT(config, '$.features.prod')) = 'OBJECT'
ORDER BY id;
