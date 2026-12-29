-- V0041: 订单身份字段规范化（方式 B 第一步：扩列 + 回填，保留旧列以支持零中断滚动发布）。
-- 目标库：config_center。部署新版 sdk-core / sdk-admin 前执行一次。
-- 待所有 sdk-core / sdk-admin 实例滚动切换完成后，再执行 V0043 完成兜底回填并删除 user_id、area_id。
ALTER TABLE game_order
    ADD COLUMN role_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '角色 ID' AFTER attach,
    ADD COLUMN original_server_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '创角原始区服 ID（合服不变）' AFTER role_id,
    ADD COLUMN current_server_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '下单时当前区服 ID' AFTER original_server_id;

UPDATE game_order
SET role_id = COALESCE(role_id, CAST(user_id AS CHAR)),
    current_server_id = COALESCE(current_server_id, CAST(area_id AS CHAR)),
    -- 身份回填不属于订单业务变更，避免触发 ON UPDATE CURRENT_TIMESTAMP。
    updated_at = updated_at
WHERE (role_id IS NULL AND user_id IS NOT NULL)
   OR (current_server_id IS NULL AND area_id IS NOT NULL);
