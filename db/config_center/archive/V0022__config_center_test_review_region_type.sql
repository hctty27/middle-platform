-- 目标数据库：config_center。用于已有库，先备份并确认约束名称后手工执行一次。
-- test_review 大区允许被渠道应用同时绑定到 test 与 review，不改变 SDK 的运行环境枚举。
ALTER TABLE config_node
    DROP CHECK chk_config_node_env_type,
    ADD CONSTRAINT chk_config_node_env_type CHECK (
        (node_type = 'region' AND (env_type IS NULL OR env_type IN ('test', 'review', 'prod', 'test_review')))
        OR (node_type <> 'region' AND env_type IS NULL)
    );
