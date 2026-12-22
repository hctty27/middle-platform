-- V0046: 运营分析工作区持久化表（钉选看板卡片 & AI 分析对话历史）
-- 仅在启用独立工作区持久化时使用；未执行时核心看板与 AI 对话仍可正常运行。

CREATE TABLE IF NOT EXISTS analytics_pinned_card (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '卡片主键',
    owner_subject VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '所属主体标识',
    game_id BIGINT NOT NULL COMMENT '所属游戏 ID',
    title VARCHAR(200) NOT NULL COMMENT '卡片标题',
    description VARCHAR(500) NOT NULL DEFAULT '' COMMENT '说明备注',
    source_type VARCHAR(32) COLLATE utf8mb4_bin NOT NULL COMMENT 'standard_api 或 semantic_sql',
    tool_name VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '工具名',
    query_payload LONGTEXT NOT NULL COMMENT 'JSON：sql / params / chart_spec',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_owner_game (owner_subject, game_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析钉选看板卡片';

CREATE TABLE IF NOT EXISTS analytics_ai_session (
    id VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '会话 ID',
    owner_subject VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '所属主体标识',
    game_id BIGINT NOT NULL COMMENT '所属游戏 ID',
    title VARCHAR(200) NOT NULL COMMENT '会话标题',
    context_json TEXT NOT NULL COMMENT 'JSON：默认筛选上下文',
    messages_json MEDIUMTEXT NOT NULL COMMENT 'JSON：对话消息与证据快照',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_session_owner_game (owner_subject, game_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析 AI 对话历史';
