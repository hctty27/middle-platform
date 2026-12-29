-- 目标数据库：config_center。先备份，在暂停旧版渠道配置写入的协调切换窗口执行。
-- 新键存在时保留其值（包括空字符串）；否则只迁移原本有效的旧值。
UPDATE sdk_channel_app
SET config = JSON_REMOVE(
    CASE
        WHEN JSON_CONTAINS_PATH(config, 'one', '$.eventReportChannel') = 0
            AND JSON_TYPE(JSON_EXTRACT(config, '$.chatAdapter')) = 'STRING'
            AND BINARY JSON_UNQUOTE(JSON_EXTRACT(config, '$.chatAdapter')) IN ('', 'fangzhou', 'wanxin')
        THEN JSON_SET(config, '$.eventReportChannel', JSON_EXTRACT(config, '$.chatAdapter'))
        ELSE config
    END,
    '$.chatAdapter'
)
WHERE JSON_CONTAINS_PATH(config, 'one', '$.chatAdapter') = 1;
