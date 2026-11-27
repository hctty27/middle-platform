-- 目标库: config_center。已有 game_order 的数据库执行一次。
ALTER TABLE game_order
    ADD COLUMN user_id INT DEFAULT NULL COMMENT '用户 ID' AFTER attach,
    ADD COLUMN area_id INT DEFAULT NULL COMMENT '下单渠道区服 ID' AFTER user_id,
    ADD COLUMN open_id TEXT DEFAULT NULL COMMENT '用户开放标识' AFTER area_id;
