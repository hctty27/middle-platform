-- 游戏客户端已统一切换到标准事件协议，清除 V0028 预置的旧事件名别名。
-- 旧 event/ext 请求、旧事件名及旧主时间字段由服务端严格拒绝。
UPDATE sdk_event_definition
SET aliases = JSON_ARRAY()
WHERE event_scope = 'game'
  AND event_code IN (
    'role_login',
    'role_create',
    'role_offline',
    'role_create_effective',
    'role_active',
    'role_chat'
  );
