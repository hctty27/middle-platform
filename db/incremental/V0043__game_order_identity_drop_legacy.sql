-- V0043: 订单身份字段规范化（方式 B 第二步：兜底回填并删除旧列 user_id、area_id）。
-- 目标库：config_center。仅在 V0041 已执行且所有 sdk-core / sdk-admin 实例均已切换至新版后执行。
UPDATE game_order
SET role_id = COALESCE(role_id, CAST(user_id AS CHAR)),
    current_server_id = COALESCE(current_server_id, CAST(area_id AS CHAR)),
    -- 身份回填不属于订单业务变更，避免触发 ON UPDATE CURRENT_TIMESTAMP。
    updated_at = updated_at
WHERE (role_id IS NULL AND user_id IS NOT NULL)
   OR (current_server_id IS NULL AND area_id IS NOT NULL);

ALTER TABLE game_order
    DROP COLUMN user_id,
    DROP COLUMN area_id;
