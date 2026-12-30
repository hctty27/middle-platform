-- 独立运营分析 MySQL 库全量初始化脚本（目标库：ops_analytics）
-- 与业务配置库 config_center 完全隔离，专存 analytics_* 持久化表。
-- 建库参考：
--   CREATE DATABASE IF NOT EXISTS ops_analytics CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
-- 执行示例：
--   mysql -h <host> -P <port> -u <user> -p ops_analytics < db/ops_analytics/schema.sql

-- ============================================================
-- 1. MCP Server 与确定性监控中心（5 张表）
-- ============================================================

CREATE TABLE IF NOT EXISTS analytics_mcp_key (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主键',
    name VARCHAR(120) NOT NULL COMMENT 'Key 名称/用途',
    key_prefix VARCHAR(24) COLLATE utf8mb4_bin NOT NULL COMMENT 'Key 前缀（展示用）',
    key_hash CHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '原始 Key 的 SHA-256 hex',
    role VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'readonly' COMMENT 'personal 动态继承用户权限；历史 Key 为 readonly 或 monitor_admin',
    allowed_game_ids_json TEXT NOT NULL COMMENT 'JSON 数组：授权游戏 ID，空数组表示全部',
    allow_semantic_sql TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否允许执行只读语义 SQL',
    rate_limit_per_min INT NOT NULL DEFAULT 60 COMMENT '每分钟请求限流',
    enabled TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否启用',
    last_used_at DATETIME(0) NULL COMMENT '最近使用时间',
    last_used_ip VARCHAR(64) NOT NULL DEFAULT '' COMMENT '最近调用 IP',
    created_by VARCHAR(128) NOT NULL DEFAULT '' COMMENT '创建人',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    owner_user_id BIGINT NULL COMMENT '个人 Key 所属 analytics_user.id，历史手动 Key 为 NULL',
    PRIMARY KEY (id),
    UNIQUE KEY uk_key_hash (key_hash),
    UNIQUE KEY uk_mcp_owner (owner_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析 MCP API Key';

CREATE TABLE IF NOT EXISTS analytics_mcp_audit_log (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主键',
    key_id BIGINT UNSIGNED NOT NULL COMMENT '关联 MCP Key ID',
    key_name VARCHAR(120) NOT NULL DEFAULT '' COMMENT 'Key 名称快照',
    tool_name VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '工具名',
    game_id BIGINT NOT NULL DEFAULT 0 COMMENT '关联游戏 ID',
    args_summary VARCHAR(500) NOT NULL DEFAULT '' COMMENT '脱敏参数摘要',
    status VARCHAR(16) COLLATE utf8mb4_bin NOT NULL COMMENT 'ok / error / denied / rate_limited',
    duration_ms INT NOT NULL DEFAULT 0 COMMENT '耗时(ms)',
    error_msg VARCHAR(500) NOT NULL DEFAULT '' COMMENT '错误信息',
    client_ip VARCHAR(64) NOT NULL DEFAULT '' COMMENT '客户端 IP',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    sso_user_id BIGINT NULL COMMENT '个人 Key 调用人的 SSO 数字 ID，历史 Key 为 NULL',
    PRIMARY KEY (id),
    KEY idx_created (created_at),
    KEY idx_key_created (key_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析 MCP 调用审计日志';

CREATE TABLE IF NOT EXISTS analytics_notify_channel (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主键',
    code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT 'AI 可读唯一别名',
    name VARCHAR(120) NOT NULL COMMENT '渠道显示名称',
    channel_type VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'feishu_webhook' COMMENT '渠道类型',
    webhook_url VARCHAR(512) NOT NULL DEFAULT '' COMMENT '机器人 Webhook URL（feishu_webhook 使用）',
    signing_secret VARCHAR(256) NOT NULL DEFAULT '' COMMENT '加签 Secret',
    target_config_json TEXT NULL COMMENT 'JSON：应用私聊等渠道目标配置（如 sso_user_ids）',
    enabled TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否启用',
    description VARCHAR(300) NOT NULL DEFAULT '' COMMENT '用途备注',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    UNIQUE KEY uk_code (code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析通知渠道白名单';

CREATE TABLE IF NOT EXISTS analytics_monitor_rule (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主键',
    name VARCHAR(160) NOT NULL COMMENT '规则名称',
    description VARCHAR(500) NOT NULL DEFAULT '' COMMENT '规则说明',
    game_id BIGINT NOT NULL COMMENT '游戏 ID',
    region_id BIGINT NOT NULL DEFAULT 0,
    server_group_id BIGINT NOT NULL DEFAULT 0,
    env VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '环境筛选，空为全部',
    channel_app_ids_json TEXT NOT NULL COMMENT 'JSON 数组：渠道包 ID',
    server_ids_json TEXT NOT NULL COMMENT 'JSON 数组：区服 ID',
    rule_type VARCHAR(32) COLLATE utf8mb4_bin NOT NULL COMMENT 'template 或 semantic_sql',
    template_code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '模板编码',
    config_json TEXT NOT NULL COMMENT 'JSON：模板参数配置',
    custom_sql TEXT NOT NULL COMMENT '自定义只读语义 SQL',
    max_lookback_days INT NULL COMMENT '语义 SQL 规则继承的最多可查最近天数，NULL 表示不限',
    comparator VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'gt' COMMENT 'gt/gte/lt/lte/eq/neq/always',
    threshold DOUBLE NOT NULL DEFAULT 0 COMMENT '告警阈值',
    severity VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'warning' COMMENT 'info/warning/critical',
    interval_seconds INT NOT NULL DEFAULT 300 COMMENT '检测周期(秒)',
    consecutive_hits INT NOT NULL DEFAULT 1 COMMENT '连续命中触发次数',
    cooldown_minutes INT NOT NULL DEFAULT 30 COMMENT '告警静默冷却(分钟)',
    notify_on_recover TINYINT(1) NOT NULL DEFAULT 1 COMMENT '恢复是否通知',
    notify_channel_ids_json TEXT NOT NULL COMMENT 'JSON 数组：通知渠道 ID',
    notify_sso_user_id BIGINT NOT NULL DEFAULT 0 COMMENT '可选：同时飞书应用私聊通知的 SSO 用户 ID（0 为不启用）',
    enabled TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否启用',
    muted_until DATETIME(0) NULL COMMENT '临时静默截止时间',
    state VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'ok' COMMENT '运行状态 ok/firing',
    consecutive_count INT NOT NULL DEFAULT 0 COMMENT '当前连续命中次数',
    last_eval_at DATETIME(0) NULL COMMENT '最近检测时间',
    last_metric_value DOUBLE NULL COMMENT '最近检测值',
    last_summary VARCHAR(500) NOT NULL DEFAULT '' COMMENT '最近检测摘要',
    last_error VARCHAR(500) NOT NULL DEFAULT '' COMMENT '最近检测错误',
    last_fired_at DATETIME(0) NULL COMMENT '最近触发时间',
    last_notified_at DATETIME(0) NULL COMMENT '最近推送时间',
    created_by VARCHAR(128) NOT NULL DEFAULT '' COMMENT '创建来源/人员',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_game_scope (game_id, region_id, server_group_id, id),
    KEY idx_game_enabled (game_id, enabled),
    KEY idx_enabled_eval (enabled, last_eval_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析监控规则';

CREATE TABLE IF NOT EXISTS analytics_monitor_event (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '主键',
    rule_id BIGINT UNSIGNED NOT NULL COMMENT '规则 ID',
    rule_name VARCHAR(160) NOT NULL DEFAULT '' COMMENT '规则名称快照',
    game_id BIGINT NOT NULL COMMENT '游戏 ID',
    region_id BIGINT NOT NULL DEFAULT 0,
    server_group_id BIGINT NOT NULL DEFAULT 0,
    env VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '环境快照，空为历史或全部',
    event_type VARCHAR(16) COLLATE utf8mb4_bin NOT NULL COMMENT 'firing/recovered/digest/test/eval_error',
    severity VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'warning' COMMENT '严重级别',
    metric_value DOUBLE NULL COMMENT '检测指标值',
    threshold DOUBLE NULL COMMENT '阈值快照',
    summary TEXT NOT NULL COMMENT '事件摘要',
    detail_json MEDIUMTEXT NOT NULL COMMENT 'JSON：样本明细',
    notify_status VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'none' COMMENT 'none/sent/failed/skipped_muted/skipped_cooldown',
    notify_error VARCHAR(500) NOT NULL DEFAULT '' COMMENT '通知失败原因',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_game_scope (game_id, region_id, server_group_id, id),
    KEY idx_rule_created (rule_id, created_at),
    KEY idx_game_created (game_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析监控事件历史';

-- ============================================================
-- 2. 工作区持久化表（可选，旧版内置 AI 钉选看板卡片与对话历史，2 张表）
-- ============================================================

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

-- 3. SSO 身份、授权与会话；存量库可重复执行本文件，不走配置中心的迁移序列。
CREATE TABLE IF NOT EXISTS analytics_user (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    sso_user_id BIGINT NOT NULL UNIQUE,
    username VARCHAR(191) NOT NULL DEFAULT '',
    display_name VARCHAR(191) NOT NULL DEFAULT '',
    avatar VARCHAR(1024) NOT NULL DEFAULT '',
    role VARCHAR(32) NOT NULL DEFAULT '',
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    sso_status VARCHAR(16) NOT NULL DEFAULT 'normal',
    all_games TINYINT(1) NOT NULL DEFAULT 0,
    data_scopes_json JSON NULL COMMENT '部分游戏的大区和区服组授权',
    max_lookback_days INT NULL COMMENT '最多可查最近天数（含今日），NULL 表示不限',
    last_login_at DATETIME NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    KEY idx_admin (role, status, sso_status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS analytics_user_game (
    user_id BIGINT NOT NULL,
    game_id BIGINT NOT NULL,
    created_by VARCHAR(128) NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, game_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS analytics_auth_session (
    session_hash BINARY(32) NOT NULL PRIMARY KEY,
    ticket_hash BINARY(32) NOT NULL UNIQUE,
    user_id BIGINT NOT NULL,
    expires_at DATETIME NOT NULL,
    last_active_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    revoked_at DATETIME NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    KEY idx_user (user_id, revoked_at),
    KEY idx_expiry (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS analytics_sso_event (
    event_id VARCHAR(64) NOT NULL PRIMARY KEY,
    event_type VARCHAR(32) NOT NULL,
    sso_user_id BIGINT NOT NULL,
    reason VARCHAR(16) NOT NULL,
    event_time BIGINT NOT NULL,
    processed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS analytics_auth_audit (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    actor VARCHAR(128) NOT NULL,
    action VARCHAR(32) NOT NULL,
    target_sso_id BIGINT NOT NULL,
    detail TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    KEY idx_target (target_sso_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- 轻量人工迁移版本台账（运行时不强依赖）。
CREATE TABLE IF NOT EXISTS schema_migrations (
    version VARCHAR(64) NOT NULL PRIMARY KEY COMMENT '迁移编号，如 V0005 或 baseline:V0004',
    description VARCHAR(255) NOT NULL DEFAULT '' COMMENT '变更说明',
    applied_by VARCHAR(64) NOT NULL DEFAULT '' COMMENT '手工执行人',
    applied_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT '执行时间（建议写入 UTC_TIMESTAMP()）'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='人工迁移版本台账';
