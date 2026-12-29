-- V0038: 将 sdk_event_archive 中的历史 role_chat 数据幂等迁移至 sdk_chat_message。
-- 执行顺序建议：先执行 V0037 建表 -> 升级重启 sdk-event-worker -> 执行本迁移 SQL -> 核对无遗漏后按需手工分批清理旧数据。
-- 注意：本脚本仅执行幂等插入，不会自动删除 sdk_event_archive 中的历史数据。

INSERT IGNORE INTO sdk_chat_message (
 id,
 channel_app_id,
 env,
 event_time_ms,
 chat_type,
 content,
 message_id,
 sender_open_id,
 sender_role_id,
 sender_role_name,
 sender_server_id,
 sender_server_num,
 sender_server_name,
 sender_role_level,
 sender_vip_level,
 sender_recharge_cent,
 sender_ip,
 recipient_open_id,
 recipient_role_id,
 recipient_role_name,
 recipient_server_id,
 recipient_server_name,
 family_id,
 family_name,
 raw_data,
 created_at
)
SELECT
 e.id,
 e.channel_app_id,
 e.env,
 CAST(e.data->>'$.event_time_ms' AS SIGNED),
 e.data->>'$.ext.chat_type',
 COALESCE(e.data->>'$.ext.content', ''),
 NULLIF(LEFT(e.data->>'$.ext.message_id', 128), ''),
 COALESCE(e.data->>'$.ext.sender.open_id', ''),
 COALESCE(e.data->>'$.ext.sender.role_id', ''),
 LEFT(COALESCE(e.data->>'$.ext.sender.role_name', ''), 128),
 COALESCE(e.data->>'$.ext.sender.original_server_id', ''),
 CASE
  WHEN (e.data->>'$.ext.sender.original_server_id') REGEXP '^[0-9]{1,18}$'
   THEN CAST(e.data->>'$.ext.sender.original_server_id' AS SIGNED)
  ELSE NULL
 END,
 LEFT(COALESCE(e.data->>'$.ext.sender.original_server_name', ''), 128),
 CASE
  WHEN (e.data->>'$.ext.sender.role_level') REGEXP '^[0-9]{1,18}$'
   THEN CAST(e.data->>'$.ext.sender.role_level' AS SIGNED)
  ELSE 0
 END,
 CASE
  WHEN (e.data->>'$.ext.sender.vip_level') REGEXP '^[0-9]{1,18}$'
   THEN CAST(e.data->>'$.ext.sender.vip_level' AS SIGNED)
  ELSE 0
 END,
 CASE
  WHEN (e.data->>'$.ext.sender.recharge_total_cent') REGEXP '^[0-9]{1,18}$'
   THEN CAST(e.data->>'$.ext.sender.recharge_total_cent' AS SIGNED)
  ELSE NULL
 END,
 NULLIF(LEFT(e.data->>'$.ext.sender.ip', 64), ''),
 NULLIF(LEFT(e.data->>'$.ext.recipient.open_id', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.recipient.role_id', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.recipient.role_name', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.recipient.original_server_id', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.recipient.original_server_name', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.family.family_id', 128), ''),
 NULLIF(LEFT(e.data->>'$.ext.family.family_name', 128), ''),
 e.data,
 e.created_at
FROM sdk_event_archive e
WHERE e.event_type = 'role_chat'
 AND JSON_VALID(e.data) = 1
 AND (e.data->>'$.event_time_ms') REGEXP '^[0-9]{1,18}$'
 AND COALESCE(e.data->>'$.ext.chat_type', '') IN ('private', 'family', 'local', 'cross_server')
 AND COALESCE(e.data->>'$.ext.sender.open_id', '') <> ''
 AND COALESCE(e.data->>'$.ext.sender.role_id', '') <> ''
 AND COALESCE(e.data->>'$.ext.sender.original_server_id', '') <> '';

-- ============================================================================
-- 可选运维操作（需由 DBA / 管理员在核对后手工执行，勿随自动脚本直接删库）
-- ============================================================================
--
-- 1. 若存量 sdk_event_archive 数据量极大（十万/百万级），建议按 created_at 时间窗口分批迁移：
--    将上方 INSERT IGNORE 语句末尾追加：
--      AND e.created_at >= '2026-12-01 00:00:00.000'
--      AND e.created_at <  '2026-12-02 00:00:00.000';
--
-- 2. 迁移核对：检查是否仍有符合条件但尚未写入 sdk_chat_message 的 role_chat 记录（预期返回 0）：
-- SELECT COUNT(*) AS missing_chat_count
-- FROM sdk_event_archive e
-- LEFT JOIN sdk_chat_message m ON m.id = e.id
-- WHERE e.event_type = 'role_chat'
--   AND JSON_VALID(e.data) = 1
--   AND (e.data->>'$.event_time_ms') REGEXP '^[0-9]{1,18}$'
--   AND COALESCE(e.data->>'$.ext.chat_type', '') IN ('private', 'family', 'local', 'cross_server')
--   AND COALESCE(e.data->>'$.ext.sender.open_id', '') <> ''
--   AND COALESCE(e.data->>'$.ext.sender.role_id', '') <> ''
--   AND COALESCE(e.data->>'$.ext.sender.original_server_id', '') <> ''
--   AND m.id IS NULL;
--
-- 3. 核对确认 missing_chat_count = 0 且新版 sdk-event-worker 稳定运行后，循环分批清理旧数据（直到影响行数为 0）：
-- DELETE FROM sdk_event_archive
-- WHERE event_type = 'role_chat'
--   AND EXISTS (SELECT 1 FROM sdk_chat_message m WHERE m.id = sdk_event_archive.id)
-- LIMIT 5000;
