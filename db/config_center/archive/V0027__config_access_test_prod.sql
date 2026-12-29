-- 目标数据库：config_access（可选接入副本）。先备份，停止旧实例。
START TRANSACTION;
UPDATE config_node SET env_type='test' WHERE node_type='region' AND env_type IN ('review','test_review');
UPDATE config_sync_state SET epoch=NULL,revision=0,updated_at=UTC_TIMESTAMP() WHERE id=1;
COMMIT;
ALTER TABLE config_node
    DROP CHECK chk_replica_node_env_type,
    ADD CONSTRAINT chk_replica_node_env_type CHECK (
        (node_type='region' AND (env_type IS NULL OR env_type IN ('test','prod')))
        OR (node_type<>'region' AND env_type IS NULL)
    );
