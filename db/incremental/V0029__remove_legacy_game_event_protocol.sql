-- 游戏客户端已统一切换到标准事件协议，关闭所有事件别名。
-- 每个 definition 仅允许使用唯一 event_code；旧事件名不再作为别名接收。
UPDATE sdk_event_definition
SET aliases = JSON_ARRAY();
