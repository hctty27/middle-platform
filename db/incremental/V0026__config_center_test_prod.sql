-- 目标数据库：config_center。仅从 V0025 之后的旧结构升级。
-- 先备份，停止所有旧版写入/读取服务，执行只读 ops/review-environment-preflight.sql。
-- 不使用 mysql --force；任一报错即停止。冲突必须人工处理，不覆盖。
DROP PROCEDURE IF EXISTS migrate_review_to_test;
DELIMITER $$
CREATE PROCEDURE migrate_review_to_test()
BEGIN
    DECLARE base_revision BIGINT;
    DECLARE changed_nodes BIGINT;
    DECLARE EXIT HANDLER FOR SQLEXCEPTION
    BEGIN
        ROLLBACK;
        RESIGNAL;
    END;

    START TRANSACTION;
    SELECT revision INTO base_revision FROM config_revision WHERE id=1 FOR UPDATE;
    IF base_revision IS NULL THEN
        SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'Missing config revision';
    END IF;
    IF EXISTS (
        SELECT 1 FROM sdk_channel_app
        WHERE test_server_group_id IS NOT NULL AND review_server_group_id IS NOT NULL
          AND test_server_group_id <> review_server_group_id
    ) THEN
        SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'Conflicting test/review groups; resolve explicitly';
    END IF;
    IF EXISTS (
        SELECT 1 FROM sdk_service_channel r
        JOIN sdk_service_channel t ON t.channel_app_id=r.channel_app_id
          AND t.service_id=r.service_id AND t.env='test'
        WHERE r.env='review' AND (r.enabled <> t.enabled OR NOT (r.config <=> t.config))
    ) THEN
        SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'Conflicting test/review service bindings; resolve explicitly';
    END IF;

    UPDATE sdk_channel_app
    SET test_server_group_id=review_server_group_id, updated_at=UTC_TIMESTAMP()
    WHERE test_server_group_id IS NULL AND review_server_group_id IS NOT NULL;

    -- 删除完全相同的重复绑定；单独存在的 review 绑定保留原 ID、配置和开关。
    DELETE r FROM sdk_service_channel r
    JOIN sdk_service_channel t ON t.channel_app_id=r.channel_app_id
      AND t.service_id=r.service_id AND t.env='test'
    WHERE r.env='review';
    UPDATE sdk_service_channel SET env='test',updated_at=UTC_TIMESTAMP() WHERE env='review';

    INSERT INTO config_node_change_log(revision,node_id,operation,created_at)
    SELECT base_revision + ROW_NUMBER() OVER (ORDER BY id),id,'UPSERT',UTC_TIMESTAMP()
    FROM config_node WHERE node_type='region' AND env_type IN ('review','test_review');
    SET changed_nodes=ROW_COUNT();
    UPDATE config_node SET env_type='test',updated_at=UTC_TIMESTAMP()
    WHERE node_type='region' AND env_type IN ('review','test_review');
    -- 世代切换触发订阅方重新拉取完整快照，版本与变更日志仍保持连续。
    UPDATE config_revision SET revision=base_revision+changed_nodes,epoch=UUID() WHERE id=1;
    COMMIT;
END$$
DELIMITER ;
CALL migrate_review_to_test();
DROP PROCEDURE migrate_review_to_test;

-- DDL 会隐式提交。只有确认所有旧版本实例已退出后才执行。
ALTER TABLE config_node
    DROP CHECK chk_config_node_env_type,
    ADD CONSTRAINT chk_config_node_env_type CHECK (
        (node_type='region' AND (env_type IS NULL OR env_type IN ('test','prod')))
        OR (node_type<>'region' AND env_type IS NULL)
    );
ALTER TABLE sdk_service_channel
    DROP CHECK chk_sdk_channel_env,
    ADD CONSTRAINT chk_sdk_channel_env CHECK (env IN ('prod','test'));
ALTER TABLE sdk_channel_app
    DROP FOREIGN KEY fk_app_review_group,
    DROP COLUMN review_server_group_id;
-- game_order.env 和历史发货地址保持不变。
