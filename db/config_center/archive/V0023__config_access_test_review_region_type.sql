-- 目标数据库：config_access。用于已有接入端库，先备份并确认约束名称后手工执行一次。
-- 配置同步副本需要允许保存 config_center 下发的 test_review 大区类型。
ALTER TABLE config_node
    DROP CHECK chk_replica_node_env_type,
    ADD CONSTRAINT chk_replica_node_env_type CHECK (
        (node_type = 'region' AND (env_type IS NULL OR env_type IN ('test', 'review', 'prod', 'test_review')))
        OR (node_type <> 'region' AND env_type IS NULL)
    );
